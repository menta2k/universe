package bootsrv

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"

	"github.com/menta2k/universe/backend/internal/biz"
)

// ComposeSource resolves mirrored Compose sysext images and their pins
// (003). A nil source disables the sysext route and Compose rendering.
type ComposeSource interface {
	// ComposePin returns the pinned SHA-256 (hex) of a Compose version.
	ComposePin(ctx context.Context, version string) (string, error)
	// ComposeImage returns the stored compose_sysext artifact of version.
	ComposeImage(ctx context.Context, version string) (*biz.Artifact, error)
	Open(ctx context.Context, a *biz.Artifact) (io.ReadCloser, error)
}

// sysextCache remembers, per stored file version (path, size, mtime) and
// pin, whether its bytes matched the pin, so a file is hashed once per
// change and a tampered one is reported once, not on every request.
type sysextCache struct {
	verdicts sync.Map // key -> bool (true = bytes match the pin)
}

// handleSysext serves GET|HEAD /boot/sysext/compose/{version} (contracts
// §1): only a stored image whose recorded hash and actual bytes match the
// version's pin. Anything else is a bare 404. There is no token: the image
// is public upstream content, and hosts check it against the pinned hash.
// To keep this open route from growing the events table, only full GETs
// and the first refusal of a tampered file are recorded.
func (s *Server) handleSysext(w http.ResponseWriter, r *http.Request) {
	ctx, version := r.Context(), r.PathValue("version")
	if s.opts.Compose == nil || !biz.ValidComposeVersion(version) {
		http.NotFound(w, r)
		return
	}
	art, f, err := s.openPinnedSysext(ctx, version)
	if err != nil {
		s.log.Debug("compose sysext refused", "version", version, "err", err)
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, art.Filename, art.UpdatedAt, f)
	if r.Method == http.MethodGet && r.Header.Get("Range") == "" {
		s.record(ctx, biz.PhaseFileServed, biz.OutcomeOK, "", "",
			map[string]any{"file": art.Filename, "kind": string(biz.ArtifactComposeSysext), "version": version})
	}
}

// openPinnedSysext opens version's stored image after checking its recorded
// hash and its bytes against the pin. The bytes are checked on the same open
// file that is then served, so a swap after the check is not served.
func (s *Server) openPinnedSysext(ctx context.Context, version string) (*biz.Artifact, io.ReadSeekCloser, error) {
	pin, err := s.opts.Compose.ComposePin(ctx, version)
	if err != nil {
		return nil, nil, fmt.Errorf("pin: %w", err)
	}
	art, err := s.opts.Compose.ComposeImage(ctx, version)
	if err != nil {
		return nil, nil, fmt.Errorf("image: %w", err)
	}
	if art.SHA256 != pin {
		s.reportTamper(ctx, version, "recorded:"+art.SHA256+"|"+pin, "recorded hash differs from the pin")
		return nil, nil, biz.ErrPinMismatch
	}
	rc, err := s.opts.Compose.Open(ctx, art)
	if err != nil {
		return nil, nil, err
	}
	f, ok := rc.(*os.File)
	if !ok {
		_ = rc.Close()
		return nil, nil, errors.New("stored image is not a file")
	}
	if err := s.checkSysextBytes(ctx, version, f, pin); err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return art, f, nil
}

// checkSysextBytes hashes f (once per file version) and rewinds it.
func (s *Server) checkSysextBytes(ctx context.Context, version string, f *os.File, pin string) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	key := fmt.Sprintf("%s|%d|%d|%s", f.Name(), st.Size(), st.ModTime().UnixNano(), pin)
	if v, ok := s.sysext.verdicts.Load(key); ok {
		if !v.(bool) {
			return biz.ErrPinMismatch
		}
		return nil
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("hash image: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	match := hex.EncodeToString(h.Sum(nil)) == pin
	s.sysext.verdicts.Store(key, match)
	if !match {
		s.reportTamper(ctx, version, key, "stored image changed on disk")
		return fmt.Errorf("stored image changed on disk: %w", biz.ErrPinMismatch)
	}
	return nil
}

// reportTamper records a refused (tampered) image once per key.
func (s *Server) reportTamper(ctx context.Context, version, key, why string) {
	if _, seen := s.sysext.verdicts.LoadOrStore("alert|"+key, false); seen {
		return
	}
	s.log.Warn("compose sysext refused", "version", version, "reason", why)
	s.record(ctx, biz.PhaseFileServed, biz.OutcomeError, "", "",
		map[string]any{"kind": string(biz.ArtifactComposeSysext), "version": version, "error": why})
}

// composePin returns the pin a Compose profile renders with ("" when the
// profile uses no Compose). A missing pin fails the render.
func (s *Server) composePin(ctx context.Context, p *biz.Profile) (string, error) {
	if p.ComposeVersion == "" {
		return "", nil
	}
	if s.opts.Compose == nil {
		return "", fmt.Errorf("compose %s: no compose mirror configured", p.ComposeVersion)
	}
	pin, err := s.opts.Compose.ComposePin(ctx, p.ComposeVersion)
	if err != nil {
		return "", fmt.Errorf("compose %s: %w", p.ComposeVersion, err)
	}
	return pin, nil
}
