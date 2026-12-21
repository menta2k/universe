package bootsrv

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/netboot/ignition"
)

// handleFlatcarIPXE serves the Flatcar PXE boot script (contracts §3.1). The
// NFS-root and ISO-serving options never apply to Flatcar.
func (s *Server) handleFlatcarIPXE(w http.ResponseWriter, r *http.Request, dec *biz.BootDecision, mac string) {
	ctx := r.Context()
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	version, err := biz.ResolveFlatcarVersion(ctx, s.artifacts, dec.Profile)
	if err != nil {
		s.record(ctx, biz.PhaseIPXEScript, biz.OutcomeError, dec.Session.ID, mac, map[string]any{
			"reason": "missing_boot_files", "os_family": string(biz.OSFlatcar),
			"channel": dec.Profile.Release, "flatcar_version": dec.Profile.FlatcarVersion, "error": err.Error(),
		})
		channel := dec.Profile.Release
		if !biz.ValidFlatcarChannel(channel) {
			channel = "unknown"
		}
		// text/plain iPXE script, nosniff; channel is one of stable|beta|alpha.
		_, _ = fmt.Fprintf(w, "#!ipxe\necho netbootd: missing Flatcar boot files (%s)\nsleep 30\nexit\n", channel) //nolint:gosec // G705: not HTML

		return
	}
	token, err := s.tokens.Issue(ctx, SeedPayload{
		SessionID: dec.Session.ID, MachineID: dec.Machine.ID,
		OSFamily: string(biz.OSFlatcar), FlatcarVersion: version, Purpose: PurposeInstall,
		DataWipe: dec.Session.DataWipeRequested,
	})
	if err != nil {
		s.fail(w, r, "ipxe", dec.Session.ID, mac, http.StatusInternalServerError, err)
		return
	}
	cmdline, err := ignition.Cmdline(ignition.Input{
		Machine: dec.Machine, Profile: dec.Profile, BootURL: s.externalURL, Token: token, Debug: s.opts.Debug,
	})
	if err != nil {
		s.fail(w, r, "ipxe", dec.Session.ID, mac, http.StatusInternalServerError, err)
		return
	}
	key := biz.ArtifactKey{OSFamily: biz.OSFlatcar, Version: version}.BootPath()
	_, _ = fmt.Fprintf(w, "#!ipxe\nkernel %s/boot/file/%s/kernel initrd=initrd %s\ninitrd %s/boot/file/%s/initrd\nboot\n",
		s.externalURL, key, cmdline, s.externalURL, key)
	s.record(ctx, biz.PhaseIPXEScript, biz.OutcomeOK, dec.Session.ID, mac,
		map[string]any{"os_family": string(biz.OSFlatcar), "flatcar_version": version})
}

// handleIgnition serves the session's install config (contracts §3.3). The
// token is not burned here (Ignition may retry); a successful fetch extends
// it to the install timeout and starts the install clock.
func (s *Server) handleIgnition(w http.ResponseWriter, r *http.Request) {
	ctx, token := r.Context(), r.PathValue("token")
	p, err := s.tokens.Resolve(ctx, token)
	if err != nil || !p.IsInstall() {
		s.record(ctx, biz.PhaseSeedServed, biz.OutcomeDenied, "", "",
			map[string]any{"reason": "invalid or expired token", "os_family": string(biz.OSFlatcar)})
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if p.OSFamily != string(biz.OSFlatcar) && p.OSFamily != string(biz.OSUbuntuCloud) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	dec, err := s.bootInfoBySession(ctx, p)
	if err != nil || dec.Session.State != biz.SessionActive {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	var cfg string
	if p.OSFamily == string(biz.OSUbuntuCloud) {
		cfg, err = s.renderCloudImageIgnition(ctx, token, p, dec)
	} else {
		cfg, err = s.renderIgnition(ctx, token, p, dec)
	}
	if err != nil {
		// Never a partial document (FR-013); never the credentials either.
		s.log.Error("ignition render failed", "session", dec.Session.ID, "err", err)
		s.record(ctx, biz.PhaseSeedServed, biz.OutcomeError, dec.Session.ID, dec.Machine.MAC,
			map[string]any{"reason": "render failed", "os_family": p.OSFamily})
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if err := s.tokens.Extend(ctx, token, s.opts.FlatcarInstallTimeout); err != nil {
		s.log.Warn("extend install token", "err", err)
	}
	if err := s.boot.MarkInstallStarted(ctx, dec.Session.ID); err != nil {
		s.log.Warn("mark install started", "err", err)
	}
	w.Header().Set("Content-Type", "application/vnd.coreos.ignition+json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, cfg) //nolint:gosec // G705: Ignition JSON, not HTML; nosniff set
	detail := map[string]any{"os_family": p.OSFamily}
	if p.OSFamily == string(biz.OSUbuntuCloud) {
		detail["image_version"] = p.ImageVersion
	} else {
		detail["flatcar_version"] = p.FlatcarVersion
	}
	s.record(ctx, biz.PhaseSeedServed, biz.OutcomeOK, dec.Session.ID, dec.Machine.MAC, detail)
}

// renderIgnition issues (once) the session's verify token and renders.
func (s *Server) renderIgnition(ctx context.Context, token string, p *SeedPayload, dec *biz.BootDecision) (string, error) {
	// Mint the first-boot verify token and the long-lived script token once, on
	// the first Ignition fetch, and persist them so retries reuse the same ones.
	dirty := false
	if p.VerifyToken == "" {
		vt, err := s.tokens.IssueTTL(ctx, SeedPayload{
			SessionID: p.SessionID, MachineID: p.MachineID, OSFamily: string(biz.OSFlatcar), Purpose: PurposeVerify,
		}, s.opts.FlatcarInstallTimeout+s.opts.VerifyTimeout)
		if err != nil {
			return "", err
		}
		p.VerifyToken = vt
		dirty = true
	}
	if s.scripts != nil && p.ScriptToken == "" {
		st, err := s.tokens.IssueTTL(ctx, SeedPayload{
			MachineID: p.MachineID, OSFamily: string(biz.OSFlatcar), Purpose: PurposeScript,
		}, s.scriptTokenTTL)
		if err != nil {
			return "", err
		}
		p.ScriptToken = st
		dirty = true
	}
	if dirty {
		if err := s.tokens.Update(ctx, token, *p); err != nil {
			return "", err
		}
	}
	pin, err := s.composePin(ctx, dec.Profile)
	if err != nil {
		return "", err
	}
	in := ignition.Input{
		Machine: dec.Machine, Profile: dec.Profile, BootURL: s.externalURL, VerifyURL: s.opts.VerifyURL,
		Token: token, VerifyToken: p.VerifyToken, FlatcarVersion: p.FlatcarVersion, Debug: s.opts.Debug,
		DataWipe: p.DataWipe, UpdateServerURL: s.opts.UpdateServerURL, ComposeSHA256: pin,
	}
	// Stage the script runner on the installed Flatcar host (005).
	if p.ScriptToken != "" {
		in.ScriptToken = p.ScriptToken
		in.ScriptInterval = s.scriptInterval
	}
	return ignition.RenderInstall(in)
}

// flatcarMirrorFiles are the only files flatcar-install fetches (§3.4).
var flatcarMirrorFiles = map[string]biz.ArtifactKind{
	biz.FlatcarUpstreamName(biz.ArtifactFlatcarImage): biz.ArtifactFlatcarImage,
	biz.FlatcarUpstreamName(biz.ArtifactSignature):    biz.ArtifactSignature,
}

// handleFlatcarMirror serves the install image and its signature for
// `flatcar-install -b <boot>/boot/flatcar` (Range, HEAD, Content-Length).
func (s *Server) handleFlatcarMirror(w http.ResponseWriter, r *http.Request) {
	version, name := r.PathValue("version"), r.PathValue("file")
	kind, ok := flatcarMirrorFiles[name]
	if !ok || !biz.ValidFlatcarVersion(version) {
		http.NotFound(w, r)
		return
	}
	art, err := s.artifacts.GetByKey(r.Context(), biz.ArtifactKey{OSFamily: biz.OSFlatcar, Version: version}, kind)
	if err != nil {
		s.record(r.Context(), biz.PhaseFileServed, biz.OutcomeError, "", "",
			map[string]any{"file": name, "flatcar_version": version, "error": "not found"})
		http.NotFound(w, r)
		return
	}
	rc, err := s.artifacts.Open(r.Context(), art)
	if err != nil {
		http.Error(w, "file unavailable", http.StatusInternalServerError)
		return
	}
	defer func() { _ = rc.Close() }()
	rs, ok := rc.(io.ReadSeeker)
	if !ok {
		http.Error(w, "file not seekable", http.StatusInternalServerError)
		return
	}
	http.ServeContent(w, r, name, art.UpdatedAt, rs)
	if !strings.EqualFold(r.Method, http.MethodHead) {
		s.record(r.Context(), biz.PhaseFileServed, biz.OutcomeOK, "", "",
			map[string]any{"file": art.Filename, "flatcar_version": version})
	}
}
