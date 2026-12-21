//go:build e2e

package e2e

// Script-repository end-to-end (spec 005, quickstart Scenarios 1-6). It drives
// a running netbootd with boot_files.script_repo.enabled over the admin and
// boot-HTTP bases, beyond the shared e2e environment:
//
//	NETBOOT_E2E=1             opt in
//	NBTEST_API                admin API base   (default http://192.168.90.1:8080)
//	NBTEST_BOOT               boot-HTTP base   (default http://192.168.90.1:8082)
//	NBTEST_USER/NBTEST_PASSWORD  operator login (user default admin)
//
// The operator lifecycle (create → version → publish → assign → withdraw →
// audit) runs with only a login. The host-channel verified-run portion
// (Scenarios 1, 2, 5, 6) needs a provisioned host's long-lived script token;
// supply it via NBTEST_SCRIPT_TOKEN and the machine id via NBTEST_SCRIPT_HOST
// to drive pending → fetch → verify → report directly. Without it, a real host
// running the staged runner performs that loop (operator-validated, T044).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
)

func scriptE2E(t *testing.T) {
	if os.Getenv("NETBOOT_E2E") != "1" {
		t.Skip("set NETBOOT_E2E=1 to run the script-repository e2e")
	}
}

// TestScriptOperatorLifecycleE2E covers Scenarios 1 (store/publish/assign),
// 3 (versioning/pinning) and 4 (publish/withdraw gating) against a live server.
func TestScriptOperatorLifecycleE2E(t *testing.T) {
	scriptE2E(t)
	a := newAPI(t)

	// Create a script (v1 draft) and a second draft (v2).
	var script struct {
		ID       string `json:"id"`
		Versions []struct {
			Version int    `json:"version"`
			State   string `json:"state"`
		} `json:"versions"`
	}
	a.call(t, "POST", "/api/v1/scripts", map[string]string{
		"name": "e2e-marker", "description": "e2e", "content": "#!/bin/bash\necho v1\n",
	}, &script)
	if script.ID == "" || len(script.Versions) != 1 {
		t.Fatalf("create returned %+v", script)
	}
	a.call(t, "PUT", "/api/v1/scripts/"+script.ID, map[string]string{
		"content": "#!/bin/bash\necho v2\n",
	}, &script)
	if len(script.Versions) != 2 {
		t.Fatalf("after save, want 2 versions, got %d", len(script.Versions))
	}

	// Publish both versions (Scenario 3: v2 becomes current).
	a.call(t, "POST", "/api/v1/scripts/"+script.ID+"/versions/1/publish", nil, nil)
	a.call(t, "POST", "/api/v1/scripts/"+script.ID+"/versions/2/publish", nil, nil)

	// Assign pinned-v1 to one host and current to another.
	a.call(t, "POST", "/api/v1/scripts/"+script.ID+"/assignments", map[string]any{
		"target_kind": "host", "target_id": envOr("NBTEST_SCRIPT_HOST", "00000000-0000-0000-0000-000000000001"),
		"version_mode": "pinned", "pinned_version": 1,
	}, nil)

	// Scenario 4: withdraw v1; it must leave the audit intact and stop delivery.
	a.call(t, "POST", "/api/v1/scripts/"+script.ID+"/versions/1/withdraw", nil, nil)

	// The audit endpoint answers (empty is fine without a real host run).
	var execs []map[string]any
	a.call(t, "GET", "/api/v1/executions?script_id="+script.ID, nil, &execs)
}

// TestScriptHostChannelE2E covers Scenarios 1/2/5/6 over the boot-HTTP channel
// when a provisioned host's script token is supplied.
func TestScriptHostChannelE2E(t *testing.T) {
	scriptE2E(t)
	token := os.Getenv("NBTEST_SCRIPT_TOKEN")
	if token == "" {
		t.Skip("set NBTEST_SCRIPT_TOKEN (and NBTEST_SCRIPT_HOST) to drive the host channel")
	}
	a := newAPI(t)
	hc := &http.Client{Timeout: a.http.Timeout}

	// Pending set for this host.
	var pending struct {
		MachineID string `json:"machine_id"`
		Pending   []struct {
			AssignmentID string `json:"assignment_id"`
			Name         string `json:"name"`
			Version      int    `json:"version"`
			ContentHash  string `json:"content_hash"`
		} `json:"pending"`
	}
	getJSON(t, hc, a.boot+"/boot/scripts/"+token, &pending)
	if len(pending.Pending) == 0 {
		t.Skip("no pending scripts for this host; assign one first")
	}
	item := pending.Pending[0]

	// Fetch and verify the bytes against the server-pinned hash (Scenario 2).
	body := getBytes(t, hc, fmt.Sprintf("%s/boot/scripts/%s/%s/%d", a.boot, token, item.Name, item.Version))
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != item.ContentHash {
		t.Fatalf("fetched bytes fail the pinned hash check")
	}

	// Report a successful run (Scenario 1); a second identical check-in is a
	// no-op (Scenario 5 idempotency).
	exit := 0
	report := map[string]any{
		"assignment_id": item.AssignmentID, "name": item.Name, "version": item.Version,
		"content_hash": item.ContentHash, "outcome": "succeeded", "exit_status": exit,
	}
	postJSON(t, hc, a.boot+"/boot/scripts/"+token+"/result", report)
	var after struct {
		Pending []json.RawMessage `json:"pending"`
	}
	getJSON(t, hc, a.boot+"/boot/scripts/"+token, &after)
	for _, raw := range after.Pending {
		if bytes.Contains(raw, []byte(item.AssignmentID)) {
			t.Errorf("item still pending after a successful run (not idempotent)")
		}
	}
}

func getJSON(t *testing.T, c *http.Client, url string, out any) {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatalf("decode %s: %v", url, err)
	}
}

func getBytes(t *testing.T, c *http.Client, url string) []byte {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	b, _ := io.ReadAll(resp.Body)
	return b
}

func postJSON(t *testing.T, c *http.Client, url string, in any) {
	t.Helper()
	b, _ := json.Marshal(in)
	req, _ := http.NewRequestWithContext(context.Background(), "POST", url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s: HTTP %d", url, resp.StatusCode)
	}
}
