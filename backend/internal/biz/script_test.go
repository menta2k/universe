package biz

import "testing"

func TestValidScriptName(t *testing.T) {
	cases := []struct {
		name string
		ok   bool
	}{
		{"harden-ssh", true},
		{"a", true},
		{"touch-marker-1", true},
		{"", false},
		{"-leading-dash", false},
		{"UpperCase", false},
		{"under_score", false},
		{"has space", false},
		{"way-too-long-" + string(make([]byte, 0)) + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", false},
	}
	for _, c := range cases {
		if got := ValidScriptName(c.name); got != c.ok {
			t.Errorf("ValidScriptName(%q) = %v, want %v", c.name, got, c.ok)
		}
	}
}

func TestValidateScriptContent(t *testing.T) {
	fields := map[string]string{}
	validateScriptContent(nil, 1<<20, fields)
	if fields["content"] == "" {
		t.Error("empty content should be rejected")
	}
	fields = map[string]string{}
	validateScriptContent([]byte("#!/bin/bash\n"), 5, fields)
	if fields["content"] == "" {
		t.Error("oversized content should be rejected")
	}
	fields = map[string]string{}
	validateScriptContent([]byte("#!/bin/bash\ntrue\n"), 1<<20, fields)
	if len(fields) != 0 {
		t.Errorf("valid content should pass, got %v", fields)
	}
}

func TestVersionStateTransitions(t *testing.T) {
	if !ScriptDraft.CanPublish() {
		t.Error("draft should be publishable")
	}
	if ScriptPublished.CanPublish() || ScriptWithdrawn.CanPublish() {
		t.Error("only draft is publishable")
	}
	if !ScriptPublished.CanWithdraw() {
		t.Error("published should be withdrawable")
	}
	if ScriptDraft.CanWithdraw() || ScriptWithdrawn.CanWithdraw() {
		t.Error("only published is withdrawable")
	}
	if !ScriptPublished.Deliverable() {
		t.Error("published should be deliverable")
	}
	if ScriptDraft.Deliverable() || ScriptWithdrawn.Deliverable() {
		t.Error("only published is deliverable")
	}
}

func TestAssignmentValidate(t *testing.T) {
	t.Run("pinned requires version", func(t *testing.T) {
		a := &Assignment{TargetKind: TargetHost, TargetID: "m1", VersionMode: VersionPinned}
		fields := map[string]string{}
		a.validate(fields)
		if fields["pinned_version"] == "" {
			t.Error("pinned mode without pinned_version should fail")
		}
	})
	t.Run("current rejects version", func(t *testing.T) {
		a := &Assignment{TargetKind: TargetHost, TargetID: "m1", VersionMode: VersionCurrent, PinnedVersion: 2}
		fields := map[string]string{}
		a.validate(fields)
		if fields["pinned_version"] == "" {
			t.Error("current mode with pinned_version should fail")
		}
	})
	t.Run("valid pinned", func(t *testing.T) {
		a := &Assignment{TargetKind: TargetHost, TargetID: "m1", VersionMode: VersionPinned, PinnedVersion: 1}
		fields := map[string]string{}
		a.validate(fields)
		if len(fields) != 0 {
			t.Errorf("valid pinned assignment should pass, got %v", fields)
		}
		if a.RerunRule != RerunOncePerVersion {
			t.Errorf("rerun_rule should default to once_per_version, got %q", a.RerunRule)
		}
	})
	t.Run("bad enums", func(t *testing.T) {
		a := &Assignment{TargetKind: "fleet", TargetID: "", VersionMode: "latest", RerunRule: "always"}
		fields := map[string]string{}
		a.validate(fields)
		for _, f := range []string{"target_kind", "target_id", "version_mode", "rerun_rule"} {
			if fields[f] == "" {
				t.Errorf("expected error for %q", f)
			}
		}
	})
}

func TestNormalizeReportedOutcome(t *testing.T) {
	zero, seven := 0, 7
	cases := []struct {
		name     string
		reported ExecutionOutcome
		exit     *int
		want     ExecutionOutcome
	}{
		{"succeeded with exit 0", ExecSucceeded, &zero, ExecSucceeded},
		{"succeeded claim with exit 7 is failed", ExecSucceeded, &seven, ExecFailed},
		{"succeeded claim with no exit is failed", ExecSucceeded, nil, ExecFailed},
		{"integrity stays terminal", ExecIntegrityFailed, nil, ExecIntegrityFailed},
		{"failed stays failed", ExecFailed, &seven, ExecFailed},
		{"host cannot self-report running", ExecRunning, &zero, ExecFailed},
		{"host cannot self-report timed_out", ExecTimedOut, nil, ExecFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := NormalizeReportedOutcome(c.reported, c.exit); got != c.want {
				t.Errorf("NormalizeReportedOutcome(%q, %v) = %q, want %q", c.reported, c.exit, got, c.want)
			}
		})
	}
}

func TestValidExecutionOutcome(t *testing.T) {
	for _, o := range []ExecutionOutcome{ExecRunning, ExecSucceeded, ExecFailed, ExecTimedOut, ExecIntegrityFailed, ExecDenied} {
		if !ValidExecutionOutcome(o) {
			t.Errorf("%q should be valid", o)
		}
	}
	if ValidExecutionOutcome("exploded") {
		t.Error("unknown outcome should be invalid")
	}
}
