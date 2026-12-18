package bootsrv

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
)

// maxVerifyBody bounds a first-boot verification report (contracts §3.6).
const maxVerifyBody = 16 << 10

// Prober checks that a host's SSH port is reachable from netbootd.
type Prober interface {
	Probe(ctx context.Context, addr string) biz.ProbeResult
}

// tcpProber dials the address with a timeout.
type tcpProber struct{ timeout time.Duration }

func (p tcpProber) Probe(ctx context.Context, addr string) biz.ProbeResult {
	d := net.Dialer{Timeout: p.timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return biz.ProbeResult{Target: addr, Error: err.Error()}
	}
	_ = conn.Close()
	return biz.ProbeResult{Target: addr, OK: true}
}

type verifyReport struct {
	Checks []biz.VerifyCheck `json:"checks"`
}

// handleVerify takes the installed host's first-boot report, probes its SSH
// port from the server side and finishes the session (research R12).
func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	ctx, token := r.Context(), r.PathValue("token")
	p, err := s.tokens.Resolve(ctx, token)
	if err != nil || p.Purpose != PurposeVerify {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	dec, err := s.bootInfoBySession(ctx, p)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	var rep verifyReport
	r.Body = http.MaxBytesReader(w, r.Body, maxVerifyBody)
	if err := json.NewDecoder(r.Body).Decode(&rep); err != nil {
		// A malformed report fails the session (verify_malformed).
		_ = s.boot.ReportVerify(ctx, p.SessionID, nil, biz.ProbeResult{Error: "not probed: malformed report"})
		_ = s.tokens.Invalidate(ctx, token)
		http.Error(w, "malformed verify report", http.StatusBadRequest)
		return
	}
	probe := s.opts.Prober.Probe(ctx, net.JoinHostPort(probeHost(dec.Machine, r), "22"))
	switch err := s.boot.ReportVerify(ctx, p.SessionID, rep.Checks, probe); {
	case err == nil:
		_ = s.tokens.Invalidate(ctx, token)
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, biz.ErrVerifyMalformed):
		_ = s.tokens.Invalidate(ctx, token)
		http.Error(w, "verify report is missing required checks", http.StatusBadRequest)
	case errors.Is(err, biz.ErrSessionNotVerifying):
		http.Error(w, "session is not awaiting verification", http.StatusConflict)
	default:
		s.log.Error("verify report failed", "session", p.SessionID, "err", err)
		http.Error(w, "verify failed", http.StatusInternalServerError)
	}
}

// probeHost is the machine's production address, else the report's source.
func probeHost(m *biz.Machine, r *http.Request) string {
	if pfx, err := netip.ParsePrefix(m.InstallNetwork.Address); err == nil {
		return pfx.Addr().String()
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
