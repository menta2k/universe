package bootsrv

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
)

// fakeScriptChannel is an in-memory ScriptChannel for route tests.
type fakeScriptChannel struct {
	pending  map[string][]biz.PendingItem // machineID -> items
	bytes    []byte
	hash     string
	fetchErr error
	reported []biz.RunResult
}

func (f *fakeScriptChannel) PendingForHost(_ context.Context, machineID string) ([]biz.PendingItem, error) {
	return f.pending[machineID], nil
}

func (f *fakeScriptChannel) FetchScript(_ context.Context, _, _ string, _ int) ([]byte, string, error) {
	if f.fetchErr != nil {
		return nil, "", f.fetchErr
	}
	return f.bytes, f.hash, nil
}

func (f *fakeScriptChannel) ReportResult(_ context.Context, _ string, r biz.RunResult) (*biz.Execution, error) {
	f.reported = append(f.reported, r)
	return &biz.Execution{AssignmentID: r.AssignmentID, Outcome: r.Outcome}, nil
}

func scriptTestServer(t *testing.T, ch ScriptChannel) (*Server, *fakeTokens) {
	t.Helper()
	tokens := newFakeTokens()
	s := &Server{log: testLog(), tokens: tokens, scripts: ch}
	return s, tokens
}

func scriptToken(t *testing.T, tokens *fakeTokens, machineID string) string {
	t.Helper()
	tok, err := tokens.IssueTTL(context.Background(),
		SeedPayload{MachineID: machineID, Purpose: PurposeScript}, time.Hour)
	if err != nil {
		t.Fatalf("issue script token: %v", err)
	}
	return tok
}

func TestScriptPendingRoute(t *testing.T) {
	ch := &fakeScriptChannel{pending: map[string][]biz.PendingItem{
		"m1": {{AssignmentID: "a1", Name: "touch-marker", Version: 1, ContentHash: "deadbeef", RerunRule: biz.RerunOncePerVersion}},
	}}
	s, tokens := scriptTestServer(t, ch)
	tok := scriptToken(t, tokens, "m1")

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boot/scripts/"+tok, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("pending status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "touch-marker") || !strings.Contains(body, `"version":1`) {
		t.Errorf("pending body missing item: %s", body)
	}
}

func TestScriptTokenSlidingRefresh(t *testing.T) {
	ch := &fakeScriptChannel{pending: map[string][]biz.PendingItem{"m1": nil}}
	s, tokens := scriptTestServer(t, ch)
	s.scriptTokenTTL = 48 * time.Hour
	tok := scriptToken(t, tokens, "m1") // issued with a 1h ttl

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boot/scripts/"+tok, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("pending status = %d, want 200", rec.Code)
	}
	// A check-in refreshes the token's lifetime to the configured window.
	if got := tokens.get(tok).ttl; got != 48*time.Hour {
		t.Errorf("token ttl after check-in = %v, want 48h (sliding refresh)", got)
	}
}

func TestScriptTokenAuthorization(t *testing.T) {
	ch := &fakeScriptChannel{}
	s, tokens := scriptTestServer(t, ch)

	// Unknown token -> 403.
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boot/scripts/unknowntoken0000000000", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("unknown token status = %d, want 403", rec.Code)
	}

	// An install-purpose token is not valid on the script channel.
	install, _ := tokens.IssueTTL(context.Background(), SeedPayload{MachineID: "m1", Purpose: PurposeInstall}, time.Hour)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boot/scripts/"+install, nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("install token on script route = %d, want 403", rec.Code)
	}
}

func TestScriptFetchRoute(t *testing.T) {
	ch := &fakeScriptChannel{bytes: []byte("#!/bin/bash\ntrue\n"), hash: "abc123"}
	s, tokens := scriptTestServer(t, ch)
	tok := scriptToken(t, tokens, "m1")

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boot/scripts/"+tok+"/touch-marker/1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("fetch status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Script-Sha256") != "abc123" {
		t.Errorf("missing content-hash header: %q", rec.Header().Get("X-Script-Sha256"))
	}
	if rec.Body.String() != "#!/bin/bash\ntrue\n" {
		t.Errorf("unexpected body: %q", rec.Body.String())
	}

	// A denied/unknown item is a 404 for the host.
	ch.fetchErr = biz.ErrScriptDenied
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boot/scripts/"+tok+"/secret/9", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("denied fetch = %d, want 404", rec.Code)
	}
}

func TestScriptResultRoute(t *testing.T) {
	ch := &fakeScriptChannel{}
	s, tokens := scriptTestServer(t, ch)
	tok := scriptToken(t, tokens, "m1")

	payload := `{"assignment_id":"a1","name":"touch-marker","version":1,"content_hash":"abc","outcome":"succeeded","exit_status":0}`
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/boot/scripts/"+tok+"/result", strings.NewReader(payload)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("result status = %d, want 204", rec.Code)
	}
	if len(ch.reported) != 1 || ch.reported[0].Outcome != biz.ExecSucceeded || ch.reported[0].Version != 1 {
		t.Errorf("result not forwarded correctly: %+v", ch.reported)
	}
}

func TestScriptRoutesAbsentWhenDisabled(t *testing.T) {
	// A server with no script channel does not register the routes.
	s := &Server{log: testLog(), tokens: newFakeTokens()}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boot/scripts/anytoken0000000000000", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("disabled script route = %d, want 404 (route not registered)", rec.Code)
	}
}
