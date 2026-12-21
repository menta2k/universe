package bootsrv

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/netboot/autoinstall"
)

// BootUsecase resolves booting machines and finalizes installs (biz layer).
type BootUsecase interface {
	BootInfo(ctx context.Context, mac string) (*biz.BootDecision, error)
	ReportInstall(ctx context.Context, sessionID string, rep biz.InstallReport) error
	// MarkInstallStarted starts a Flatcar session's install clock at its
	// first Ignition fetch (research R14); later calls leave it unchanged.
	MarkInstallStarted(ctx context.Context, sessionID string) error
	// ReportVerify finishes a verifying Flatcar session (research R12).
	ReportVerify(ctx context.Context, sessionID string, checks []biz.VerifyCheck, probe biz.ProbeResult) error
	// RecordCloudBootFiles pins the Ubuntu cloud-image versions a session
	// booted with (004), when its boot script is served.
	RecordCloudBootFiles(ctx context.Context, sessionID, imageVersion, supportID, liveVersion string) error
}

// CloudImageSource resolves the ready Ubuntu cloud image for a profile (004).
type CloudImageSource interface {
	ReadyCloudImages(ctx context.Context, release string) ([]string, error)
	GetCloudImage(ctx context.Context, release, version string) (*biz.CloudImage, error)
	NewestSupportSet(ctx context.Context) (*biz.Artifact, error)
}

// ArtifactSource opens boot file content for streaming.
type ArtifactSource interface {
	GetByKey(ctx context.Context, key biz.ArtifactKey, kind biz.ArtifactKind) (*biz.Artifact, error)
	GetByFilename(ctx context.Context, filename string) (*biz.Artifact, error)
	Open(ctx context.Context, a *biz.Artifact) (io.ReadCloser, error)
	ListFlatcarVersions(ctx context.Context, channel string) ([]string, error)
	FlatcarVersionComplete(ctx context.Context, version string) (bool, error)
}

// CredentialMinter creates a one-time password hash per session (FR-018).
type CredentialMinter interface {
	MintOneTime() (hash string, err error)
}

// Server implements the machine-facing boot HTTP endpoints (contracts §3).
type Server struct {
	sysext      sysextCache // 003: verified Compose images
	externalURL string
	boot        BootUsecase
	artifacts   ArtifactSource
	cloud       CloudImageSource
	tokens      Tokens
	creds       CredentialMinter
	events      *biz.EventRecorder
	log         *slog.Logger
	httpSrv     *http.Server
	opts        BootOptions
	// scripts delivers the script repository to hosts (005); nil disables the
	// routes entirely (Secure by Default).
	scripts ScriptChannel
	// scriptTokenTTL is the lifetime of a host's long-lived script token (also
	// the sliding window the host-channel refreshes on each check-in);
	// scriptInterval is how often the staged runner polls.
	scriptTokenTTL time.Duration
	scriptInterval time.Duration
}

// BootOptions selects how the installer's root filesystem is delivered.
// NFSRoot (low memory) takes precedence over ServeISO (url=, RAM-heavy); with
// neither, only registered machines with pre-uploaded artifacts boot.
type BootOptions struct {
	// ServeISO adds root=/dev/ram0 ... url=<iso> so casper downloads the whole
	// ISO into RAM.
	ServeISO bool
	// NFSRoot adds netboot=nfs boot=casper nfsroot=<ip>:<export>/<release> so
	// casper mounts the squashfs live over NFS (low memory).
	NFSRoot bool
	// NFSServerIP is the address casper mounts the NFS root from (the
	// provisioning interface IP).
	NFSServerIP string
	// NFSExportRoot is the server-absolute directory the NFS server exports;
	// each release's tree lives at <NFSExportRoot>/<release>. Empty falls back
	// to "" so the path is just /<release> (legacy single-root export).
	NFSExportRoot string

	// Flatcar (002-flatcar). NFSRoot/ServeISO never apply to Flatcar.
	// Debug adds flatcar.autologin to the live kernel command line.
	Debug bool
	// VerifyURL is the base the installed host posts its verification to;
	// empty means the external boot URL.
	VerifyURL string
	// FlatcarInstallTimeout is the install token's lifetime from the first
	// Ignition fetch; VerifyTimeout bounds first-boot verification.
	FlatcarInstallTimeout time.Duration
	VerifyTimeout         time.Duration
	// Prober checks SSH reachability of a verifying host (nil: TCP dial).
	Prober Prober
	// UpdateServerURL is the internal Flatcar update server (003); empty
	// means none is configured.
	UpdateServerURL string
	// Compose serves mirrored Compose sysext images and their pins (003).
	Compose ComposeSource
}

func NewServer(
	externalURL string, boot BootUsecase, artifacts ArtifactSource, cloud CloudImageSource,
	tokens Tokens, creds CredentialMinter, events *biz.EventRecorder, log *slog.Logger,
	opts BootOptions,
) *Server {
	if opts.FlatcarInstallTimeout <= 0 {
		opts.FlatcarInstallTimeout = 90 * time.Minute
	}
	if opts.VerifyTimeout <= 0 {
		opts.VerifyTimeout = 30 * time.Minute
	}
	if opts.Prober == nil {
		opts.Prober = tcpProber{timeout: 5 * time.Second}
	}
	return &Server{
		externalURL: strings.TrimRight(externalURL, "/"),
		boot:        boot, artifacts: artifacts, cloud: cloud, tokens: tokens,
		creds: creds, events: events, log: log, opts: opts,
	}
}

// Handler builds the boot route mux.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /boot/ipxe/{mac}", s.handleIPXE)
	mux.HandleFunc("GET /boot/iso/{file}", s.handleISO)
	mux.HandleFunc("GET /boot/file/{release}/{kind}", s.handleFile)
	mux.HandleFunc("GET /boot/seed/{token}/user-data", s.handleUserData)
	mux.HandleFunc("GET /boot/seed/{token}/meta-data", s.handleMetaData)
	mux.HandleFunc("GET /boot/seed/{token}/vendor-data", s.handleVendorData)
	mux.HandleFunc("POST /boot/report/{token}", s.handleReport)
	// Flatcar (contracts §3.3–3.6). GET routes also match HEAD.
	mux.HandleFunc("GET /boot/ignition/{token}", s.handleIgnition)
	mux.HandleFunc("GET /boot/flatcar/{version}/{file}", s.handleFlatcarMirror)
	// Ubuntu cloud image (004, contracts §3). GET routes also match HEAD.
	mux.HandleFunc("GET /boot/cloud-image/support/{file}", s.handleCloudImageSupport)
	mux.HandleFunc("GET /boot/cloud-image/{version}/{file}", s.handleCloudImageDisk)
	mux.HandleFunc("POST /boot/verify/{token}", s.handleVerify)
	mux.HandleFunc("GET /boot/sysext/compose/{version}", s.handleSysext)
	// Script repository (005). Registered only when enabled (Secure by
	// Default); whole-segment wildcards per Go ServeMux.
	if s.scripts != nil {
		mux.HandleFunc("GET /boot/scripts/{token}", s.handleScriptPending)
		mux.HandleFunc("GET /boot/scripts/{token}/{name}/{version}", s.handleScriptFetch)
		mux.HandleFunc("POST /boot/scripts/{token}/result", s.handleScriptResult)
	}
	return mux
}

func (s *Server) ListenAndServe(addr string) error {
	s.httpSrv = &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.log.Info("boot http server listening", "addr", addr)
	if err := s.httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("boot http server: %w", err)
	}
	return nil
}

func (s *Server) Shutdown(ctx context.Context) error {
	if s.httpSrv == nil {
		return nil
	}
	return s.httpSrv.Shutdown(ctx)
}

// handleIPXE serves the per-machine iPXE script (contracts §3).
func (s *Server) handleIPXE(w http.ResponseWriter, r *http.Request) {
	mac := r.PathValue("mac")
	dec, err := s.boot.BootInfo(r.Context(), mac)
	if err != nil {
		// No active session: tell iPXE to fall through to local boot.
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "#!ipxe\nexit\n")
		return
	}
	switch dec.Profile.OSFamily {
	case biz.OSFlatcar:
		s.handleFlatcarIPXE(w, r, dec, mac)
		return
	case biz.OSUbuntuCloud:
		s.handleCloudImageIPXE(w, r, dec, mac)
		return
	case biz.OSUbuntu, "":
	default:
		s.fail(w, r, "ipxe", dec.Session.ID, mac, http.StatusInternalServerError,
			fmt.Errorf("unsupported os family %q", dec.Profile.OSFamily))
		return
	}

	hash, err := s.creds.MintOneTime()
	if err != nil {
		s.fail(w, r, "ipxe", dec.Session.ID, mac, http.StatusInternalServerError, err)
		return
	}
	token, err := s.tokens.Issue(r.Context(), SeedPayload{
		SessionID: dec.Session.ID, MachineID: dec.Machine.ID, PasswordHash: hash,
	})
	if err != nil {
		s.fail(w, r, "ipxe", dec.Session.ID, mac, http.StatusInternalServerError, err)
		return
	}

	in := autoinstall.Input{
		Machine: dec.Machine, Profile: dec.Profile, Session: dec.Session,
		BootURL: s.externalURL, SeedToken: token, OneTimePasswordHash: hash,
	}
	cmdline, err := autoinstall.Cmdline(in)
	if err != nil {
		s.fail(w, r, "ipxe", dec.Session.ID, mac, http.StatusInternalServerError, err)
		return
	}
	script := s.ipxeScript(dec, cmdline)

	w.Header().Set("Content-Type", "text/plain")
	_, _ = io.WriteString(w, script)
	s.record(r.Context(), biz.PhaseIPXEScript, biz.OutcomeOK, dec.Session.ID, mac, nil)
}

func (s *Server) ipxeScript(dec *biz.BootDecision, cmdline string) string {
	base := s.externalURL
	rel := string(dec.Profile.UbuntuRelease)
	switch {
	case s.opts.NFSRoot:
		// Low-memory path: casper mounts the squashfs live over NFS (paged) via
		// netboot=nfs, instead of buffering the whole ISO in RAM. Each release's
		// ISO is loop-mounted under the export at <NFSExportRoot>/<release>, so
		// the path is derived from the release with no per-release hardcode.
		//
		// Networking is left under cloud-init/subiquity control (its default is
		// DHCP on the boot NIC) so the installer gets a resolver and apt can
		// reach the mirror. An earlier network-config=disabled here (to keep
		// cloud-init off the NFS NIC) left /etc/resolv.conf empty, so every
		// extra-package install failed with apt exit status 100; seeding
		// resolv.conf from the autoinstall did not survive into curtin's target,
		// whereas the cloud-init-managed DHCP path installs cleanly end to end.
		cmdline = fmt.Sprintf(
			"netboot=nfs boot=casper nfsroot=%s:%s/%s ip=dhcp %s",
			s.opts.NFSServerIP, s.opts.NFSExportRoot, rel, cmdline)
	case s.opts.ServeISO:
		// When serving the ISO, prepend the parameters casper needs to download
		// and loop-mount the live filesystem over HTTP (per Ubuntu's netboot
		// docs): root=/dev/ram0 ramdisk_size=... engages the ramdisk boot,
		// ip=dhcp brings networking up, and url=<...>.iso must end in .iso so
		// casper recognises it as a fetchable image. Loads the whole ISO into
		// RAM, so the target needs ~12 GB+.
		cmdline = fmt.Sprintf(
			"root=/dev/ram0 ramdisk_size=1500000 ip=dhcp url=%s/boot/iso/%s.iso %s",
			base, rel, cmdline)
	}
	var b strings.Builder
	b.WriteString("#!ipxe\n")
	fmt.Fprintf(&b, "kernel %s/boot/file/%s/kernel initrd=initrd %s\n", base, rel, cmdline)
	fmt.Fprintf(&b, "initrd %s/boot/file/%s/initrd\n", base, rel)
	b.WriteString("boot\n")
	return b.String()
}

// handleISO serves the release install ISO with HTTP range support so casper
// can fetch its root filesystem. The daemon must have the ISO stored (uploaded
// or auto-fetched); missing ISO is a 404.
func (s *Server) handleISO(w http.ResponseWriter, r *http.Request) {
	// The URL ends in "<release>.iso" so casper recognises it; that is exactly
	// the stored artifact filename, so look it up directly.
	art, err := s.artifacts.GetByFilename(r.Context(), r.PathValue("file"))
	if err != nil {
		http.Error(w, "iso not found", http.StatusNotFound)
		return
	}
	rc, err := s.artifacts.Open(r.Context(), art)
	if err != nil {
		http.Error(w, "iso unavailable", http.StatusInternalServerError)
		return
	}
	defer func() { _ = rc.Close() }()
	rs, ok := rc.(io.ReadSeeker)
	if !ok {
		http.Error(w, "iso not seekable", http.StatusInternalServerError)
		return
	}
	// ServeContent handles Range/If-Range/Content-Length so casper can fetch
	// the filesystem in chunks.
	http.ServeContent(w, r, art.Filename, art.UpdatedAt, rs)
	s.record(r.Context(), biz.PhaseFileServed, biz.OutcomeOK, "", "",
		map[string]any{"file": art.Filename})
}

// handleFile streams a kernel or initrd with a Content-Length (iPXE speed).
func (s *Server) handleFile(w http.ResponseWriter, r *http.Request) {
	release := r.PathValue("release")
	key, err := biz.ParseBootKey(release)
	if err != nil {
		http.Error(w, "unknown boot file key", http.StatusNotFound)
		return
	}
	kindParam := r.PathValue("kind")
	var kind biz.ArtifactKind
	switch kindParam {
	case "kernel":
		kind = biz.ArtifactKernel
	case "initrd":
		kind = biz.ArtifactInitrd
	default:
		http.Error(w, "unknown artifact kind", http.StatusNotFound)
		return
	}

	art, err := s.artifacts.GetByKey(r.Context(), key, kind)
	if err != nil {
		s.record(r.Context(), biz.PhaseFileServed, biz.OutcomeError, "", "",
			map[string]any{"release": release, "kind": kindParam, "error": "not found"})
		http.Error(w, "artifact not found", http.StatusNotFound)
		return
	}
	rc, err := s.artifacts.Open(r.Context(), art)
	if err != nil {
		http.Error(w, "artifact unavailable", http.StatusInternalServerError)
		return
	}
	defer rc.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", art.SizeBytes))
	n, _ := io.Copy(w, rc)
	s.record(r.Context(), biz.PhaseFileServed, biz.OutcomeOK, "", "",
		map[string]any{"file": art.Filename, "bytes": n})
}

// handleUserData renders and serves the per-session autoinstall document.
func (s *Server) handleUserData(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	payload, err := s.tokens.Resolve(r.Context(), token)
	if err != nil || !payload.IsInstall() {
		s.record(r.Context(), biz.PhaseSeedServed, biz.OutcomeDenied, "", "",
			map[string]any{"reason": "invalid or expired token"})
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !payload.usesAutoinstall() {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	dec, err := s.bootInfoBySession(r.Context(), payload)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	userData, _, err := autoinstall.Render(autoinstall.Input{
		Machine: dec.Machine, Profile: dec.Profile, Session: dec.Session,
		BootURL: s.externalURL, SeedToken: token, OneTimePasswordHash: payload.PasswordHash,
	})
	if err != nil {
		// Never serve a partial document (FR-008); fail the boot.
		s.fail(w, r, "seed", dec.Session.ID, dec.Machine.MAC, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "text/cloud-config")
	_, _ = io.WriteString(w, userData)
	s.record(r.Context(), biz.PhaseSeedServed, biz.OutcomeOK, dec.Session.ID, dec.Machine.MAC, nil)
}

func (s *Server) handleMetaData(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	payload, err := s.tokens.Resolve(r.Context(), token)
	if err != nil || !payload.IsInstall() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !payload.usesAutoinstall() {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	dec, err := s.bootInfoBySession(r.Context(), payload)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	_, metaData, err := autoinstall.Render(autoinstall.Input{
		Machine: dec.Machine, Profile: dec.Profile, Session: dec.Session,
		BootURL: s.externalURL, SeedToken: token, OneTimePasswordHash: payload.PasswordHash,
	})
	if err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = io.WriteString(w, metaData)
}

// handleVendorData returns an empty document subiquity still expects.
func (s *Server) handleVendorData(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
}

const (
	maxReportBody = 256 << 10
	maxLogTail    = 64 << 10
)

// handleReport finalizes a session from the installer callback (idempotent).
func (s *Server) handleReport(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	payload, err := s.tokens.Resolve(r.Context(), token)
	if err != nil || !payload.IsInstall() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	// Bound the form (log_tail is stored as session evidence).
	r.Body = http.MaxBytesReader(w, r.Body, maxReportBody)
	status := r.FormValue("status")
	if status == "" {
		status = "ok"
	}
	logTail := r.FormValue("log_tail")
	if len(logTail) > maxLogTail {
		logTail = logTail[len(logTail)-maxLogTail:] // keep the end: the failure
	}
	rep := biz.InstallReport{Status: status, LogTail: logTail,
		Reason: r.FormValue("reason"), Found: r.FormValue("found")}
	if err := s.boot.ReportInstall(r.Context(), payload.SessionID, rep); err != nil {
		http.Error(w, "report failed", http.StatusInternalServerError)
		return
	}
	// Terminal state reached: burn the token (FR-018).
	_ = s.tokens.Invalidate(r.Context(), token)
	w.WriteHeader(http.StatusNoContent)
}

// bootInfoBySession re-resolves the decision via the machine's MAC. The token
// payload carries machine/session ids; we look up by MAC to reuse BootInfo.
func (s *Server) bootInfoBySession(ctx context.Context, p *SeedPayload) (*biz.BootDecision, error) {
	// BootInfo is keyed by MAC; the seed is bound to an active session, so a
	// direct session lookup is provided by the usecase via MachineID's MAC.
	return s.boot.(sessionResolver).BootInfoBySession(ctx, p.SessionID)
}

// sessionResolver is an optional extension implemented by the usecase to
// resolve a decision directly from a session id (used by the seed endpoints).
type sessionResolver interface {
	BootInfoBySession(ctx context.Context, sessionID string) (*biz.BootDecision, error)
}

func (s *Server) record(ctx context.Context, phase biz.Phase, outcome biz.Outcome, sessionID, mac string, detail map[string]any) {
	if s.events == nil {
		return
	}
	s.events.Record(ctx, biz.Event{
		SessionID: sessionID, MachineMAC: mac, Phase: phase, Outcome: outcome, Detail: detail,
	})
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, endpoint, sessionID, mac string, code int, err error) {
	s.log.Error("boot endpoint failed", "endpoint", endpoint, "session", sessionID, "err", err)
	s.record(r.Context(), biz.PhaseSessionFailed, biz.OutcomeError, sessionID, mac,
		map[string]any{"endpoint": endpoint, "error": err.Error()})
	http.Error(w, "internal error", code)
}
