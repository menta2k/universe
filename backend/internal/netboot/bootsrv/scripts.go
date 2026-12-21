package bootsrv

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
)

// ScriptChannel is the host-facing side of the script repository the boot
// server delivers (005). It is injected only when the feature is enabled, so
// the routes do not exist on an unconfigured server (Secure by Default).
type ScriptChannel interface {
	// PendingForHost resolves the host's pending script items.
	PendingForHost(ctx context.Context, machineID string) ([]biz.PendingItem, error)
	// FetchScript returns the bytes (and content hash) the host is authorized
	// to fetch for (name, version).
	FetchScript(ctx context.Context, machineID, name string, version int) ([]byte, string, error)
	// ReportResult records one run the host reports.
	ReportResult(ctx context.Context, machineID string, r biz.RunResult) (*biz.Execution, error)
}

// WithScripts enables the host-facing script-delivery routes and configures the
// provision-time staging (token lifetime and runner poll interval). Called from
// wiring only when boot_files.script_repo.enabled is set.
func (s *Server) WithScripts(c ScriptChannel, tokenTTL, interval time.Duration) *Server {
	if tokenTTL <= 0 {
		tokenTTL = 720 * time.Hour
	}
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	s.scripts = c
	s.scriptTokenTTL = tokenTTL
	s.scriptInterval = interval
	return s
}

const maxScriptResultBody = 64 << 10

// resolveScriptToken resolves a script-runner token to its machine id, or
// records a denial and writes 403.
func (s *Server) resolveScriptToken(w http.ResponseWriter, r *http.Request) (machineID string, ok bool) {
	token := r.PathValue("token")
	payload, err := s.tokens.Resolve(r.Context(), token)
	if err != nil || !payload.IsScript() {
		s.record(r.Context(), biz.PhaseScriptServed, biz.OutcomeDenied, "", "",
			map[string]any{"reason": "invalid or expired script token"})
		http.Error(w, "forbidden", http.StatusForbidden)
		return "", false
	}
	// Sliding window: a host that keeps checking in keeps its token alive.
	if s.scriptTokenTTL > 0 {
		if err := s.tokens.Extend(r.Context(), token, s.scriptTokenTTL); err != nil {
			s.log.Warn("extend script token failed", "err", err)
		}
	}
	return payload.MachineID, true
}

// pendingResponse is the GET /boot/scripts/{token} body (host-channel §1).
type pendingResponse struct {
	MachineID string        `json:"machine_id"`
	Pending   []pendingItem `json:"pending"`
}

type pendingItem struct {
	AssignmentID string `json:"assignment_id"`
	Name         string `json:"name"`
	Version      int    `json:"version"`
	ContentHash  string `json:"content_hash"`
	RerunRule    string `json:"rerun_rule"`
}

// handleScriptPending serves the host's resolved pending items.
func (s *Server) handleScriptPending(w http.ResponseWriter, r *http.Request) {
	machineID, ok := s.resolveScriptToken(w, r)
	if !ok {
		return
	}
	items, err := s.scripts.PendingForHost(r.Context(), machineID)
	if err != nil {
		s.log.Error("script pending failed", "machine", machineID, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	resp := pendingResponse{MachineID: machineID, Pending: make([]pendingItem, 0, len(items))}
	for _, it := range items {
		resp.Pending = append(resp.Pending, pendingItem{
			AssignmentID: it.AssignmentID, Name: it.Name, Version: it.Version,
			ContentHash: it.ContentHash, RerunRule: string(it.RerunRule),
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// handleScriptFetch streams the verified bytes for an authorized item.
func (s *Server) handleScriptFetch(w http.ResponseWriter, r *http.Request) {
	machineID, ok := s.resolveScriptToken(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	version, err := parseVersion(r.PathValue("version"))
	if err != nil {
		http.Error(w, "bad version", http.StatusNotFound)
		return
	}
	body, hash, err := s.scripts.FetchScript(r.Context(), machineID, name, version)
	if err != nil {
		// A denied/unknown item is a 404 for the host; the usecase records the
		// denial as a terminal execution (FR-016).
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Script-Sha256", hash)
	// Script bytes are served as an octet-stream download to the host runner
	// (never rendered as HTML), and were integrity-verified against the pinned
	// hash before this point.
	_, _ = w.Write(body) // #nosec G705 -- octet-stream to a host, not an HTML response
	s.record(r.Context(), biz.PhaseScriptServed, biz.OutcomeOK, "", "",
		map[string]any{"machine": machineID, "name": name, "version": version})
}

// scriptResultBody is the POST /boot/scripts/{token}/result body.
type scriptResultBody struct {
	AssignmentID  string     `json:"assignment_id"`
	Name          string     `json:"name"`
	Version       int        `json:"version"`
	ContentHash   string     `json:"content_hash"`
	Outcome       string     `json:"outcome"`
	ExitStatus    *int       `json:"exit_status"`
	OutputExcerpt string     `json:"output_excerpt"`
	StartedAt     *time.Time `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at"`
}

// handleScriptResult records one run reported by the host (idempotent).
func (s *Server) handleScriptResult(w http.ResponseWriter, r *http.Request) {
	machineID, ok := s.resolveScriptToken(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxScriptResultBody)
	var body scriptResultBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	result := biz.RunResult{
		AssignmentID: body.AssignmentID, Name: body.Name, Version: body.Version,
		ContentHash: body.ContentHash, Outcome: biz.ExecutionOutcome(body.Outcome),
		ExitStatus: body.ExitStatus, OutputExcerpt: body.OutputExcerpt,
		StartedAt: body.StartedAt, FinishedAt: body.FinishedAt,
	}
	if _, err := s.scripts.ReportResult(r.Context(), machineID, result); err != nil {
		http.Error(w, "report failed", http.StatusInternalServerError)
		return
	}
	s.record(r.Context(), biz.PhaseScriptResult, biz.OutcomeOK, "", "",
		map[string]any{"machine": machineID, "name": body.Name, "version": body.Version, "outcome": body.Outcome})
	w.WriteHeader(http.StatusNoContent)
}

// parseVersion parses a positive version number from a path segment.
func parseVersion(s string) (int, error) {
	n := 0
	if s == "" {
		return 0, errors.New("empty version")
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, errors.New("non-numeric version")
		}
		n = n*10 + int(c-'0')
		if n > 1<<30 {
			return 0, errors.New("version too large")
		}
	}
	if n < 1 {
		return 0, errors.New("version must be >= 1")
	}
	return n, nil
}
