package biz

import (
	"context"
	"regexp"
	"time"
)

// Script repository domain (005). A Script groups immutable, fingerprinted
// ScriptVersions; an Assignment makes a published version eligible for a host
// or group; an Execution records one host's attempt to run one resolved
// version. Script bytes live in the artifact store keyed by content hash.

// scriptNameRe is the slug a script (and a host group) name must match.
var scriptNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

const maxScriptDescription = 1000

// ScriptVersionState is the lifecycle of one version (R8). Only published is
// deliverable; withdrawn is terminal.
type ScriptVersionState string

const (
	ScriptDraft     ScriptVersionState = "draft"
	ScriptPublished ScriptVersionState = "published"
	ScriptWithdrawn ScriptVersionState = "withdrawn"
)

// TargetKind selects what an assignment points at.
type TargetKind string

const (
	TargetHost  TargetKind = "host"
	TargetGroup TargetKind = "group"
)

// VersionMode selects which version an assignment delivers.
type VersionMode string

const (
	VersionPinned  VersionMode = "pinned"
	VersionCurrent VersionMode = "current"
)

// RerunRule bounds how often an assignment runs on a host.
type RerunRule string

const (
	RerunOncePerVersion RerunRule = "once_per_version"
	RerunOnce           RerunRule = "once"
)

// ExecutionOutcome is the terminal (or running) state of one run. It is a
// distinct type from the event-store Outcome.
type ExecutionOutcome string

const (
	ExecRunning         ExecutionOutcome = "running"
	ExecSucceeded       ExecutionOutcome = "succeeded"
	ExecFailed          ExecutionOutcome = "failed"
	ExecTimedOut        ExecutionOutcome = "timed_out"
	ExecIntegrityFailed ExecutionOutcome = "integrity_failed"
	ExecDenied          ExecutionOutcome = "denied"
)

// Script is a named, operator-owned bash script; it groups its versions.
type Script struct {
	ID          string
	Name        string
	Description string
	Owner       string
	// CurrentVersion is the latest published, non-withdrawn version number;
	// 0 means none is deliverable.
	CurrentVersion int
	Versions       []ScriptVersion
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// ScriptVersion is an immutable snapshot of a script's contents.
type ScriptVersion struct {
	ID          string
	ScriptID    string
	Version     int
	ContentHash string
	SizeBytes   int64
	State       ScriptVersionState
	CreatedBy   string
	CreatedAt   time.Time
	PublishedAt *time.Time
	WithdrawnAt *time.Time
}

// Assignment makes a script eligible for a host or group.
type Assignment struct {
	ID            string
	ScriptID      string
	TargetKind    TargetKind
	TargetID      string
	VersionMode   VersionMode
	PinnedVersion int // 0 unless VersionMode is pinned
	RerunRule     RerunRule
	CreatedBy     string
	CreatedAt     time.Time
	RevokedAt     *time.Time
}

// Execution is one attempt by one host to run one resolved version.
type Execution struct {
	ID            string
	AssignmentID  string
	MachineID     string
	ScriptID      string
	ScriptName    string
	Version       int
	ContentHash   string
	Outcome       ExecutionOutcome
	ExitStatus    *int
	OutputExcerpt string
	StartedAt     *time.Time
	FinishedAt    *time.Time
	ReportedAt    *time.Time
	CreatedAt     time.Time
}

// HostGroup is a static, named set of machines targetable by an assignment.
type HostGroup struct {
	ID               string
	Name             string
	MemberMachineIDs []string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// ValidScriptName reports whether name is a valid script/group slug.
func ValidScriptName(name string) bool { return scriptNameRe.MatchString(name) }

// validateScriptMeta checks a script's name and description, collecting
// per-field messages.
func validateScriptMeta(name, description string, fields map[string]string) {
	if !ValidScriptName(name) {
		fields["name"] = "must be a slug: lowercase letters, digits and dashes, 1-63 chars"
	}
	if len(description) > maxScriptDescription {
		fields["description"] = "must be at most 1000 characters"
	}
}

// validateScriptContent checks script bytes against the configured bound.
func validateScriptContent(content []byte, maxBytes int64, fields map[string]string) {
	switch {
	case len(content) == 0:
		fields["content"] = "must not be empty"
	case maxBytes > 0 && int64(len(content)) > maxBytes:
		fields["content"] = "exceeds the maximum script size"
	default:
		if msg := checkScriptSyntax(content); msg != "" {
			fields["content"] = msg
		}
	}
}

// CanPublish reports whether a version in this state may be published.
func (s ScriptVersionState) CanPublish() bool { return s == ScriptDraft }

// CanWithdraw reports whether a version in this state may be withdrawn.
func (s ScriptVersionState) CanWithdraw() bool { return s == ScriptPublished }

// Deliverable reports whether a version in this state may be served to a host.
func (s ScriptVersionState) Deliverable() bool { return s == ScriptPublished }

// ValidTargetKind / ValidVersionMode / ValidRerunRule / ValidExecutionOutcome
// report whether a value is a known enum member.
func ValidTargetKind(k TargetKind) bool   { return k == TargetHost || k == TargetGroup }
func ValidVersionMode(m VersionMode) bool { return m == VersionPinned || m == VersionCurrent }
func ValidRerunRule(r RerunRule) bool {
	return r == RerunOncePerVersion || r == RerunOnce
}

func ValidExecutionOutcome(o ExecutionOutcome) bool {
	switch o {
	case ExecRunning, ExecSucceeded, ExecFailed, ExecTimedOut, ExecIntegrityFailed, ExecDenied:
		return true
	}
	return false
}

// validateAssignment checks an assignment's enum fields and the pinned-iff-
// pinned invariant, collecting per-field messages. It defaults empty optional
// fields in place.
func (a *Assignment) validate(fields map[string]string) {
	if !ValidTargetKind(a.TargetKind) {
		fields["target_kind"] = "must be host or group"
	}
	if a.TargetID == "" {
		fields["target_id"] = "is required"
	}
	if a.RerunRule == "" {
		a.RerunRule = RerunOncePerVersion
	} else if !ValidRerunRule(a.RerunRule) {
		fields["rerun_rule"] = "must be once_per_version or once"
	}
	switch a.VersionMode {
	case VersionPinned:
		if a.PinnedVersion < 1 {
			fields["pinned_version"] = "is required when version_mode is pinned"
		}
	case VersionCurrent:
		if a.PinnedVersion != 0 {
			fields["pinned_version"] = "must not be set when version_mode is current"
		}
	default:
		fields["version_mode"] = "must be pinned or current"
	}
}

// NormalizeReportedOutcome maps a host-reported outcome and exit status onto
// the recorded outcome, enforcing the execution invariants: a "succeeded"
// claim with a non-zero exit is recorded as failed; integrity_failed/denied
// stay terminal. Any outcome the host is not allowed to self-report
// (running/timed_out) is treated as failed.
func NormalizeReportedOutcome(reported ExecutionOutcome, exitStatus *int) ExecutionOutcome {
	switch reported {
	case ExecSucceeded:
		if exitStatus != nil && *exitStatus == 0 {
			return ExecSucceeded
		}
		return ExecFailed
	case ExecIntegrityFailed:
		return ExecIntegrityFailed
	case ExecFailed:
		return ExecFailed
	default:
		// running, timed_out, denied, or unknown reported by a host: a host
		// never self-reports these as a result; treat as a failed run.
		return ExecFailed
	}
}

// ---------------------------------------------------------------------------
// Repository interfaces (defined where the usecase uses them; implemented in
// the data layer).
// ---------------------------------------------------------------------------

// ScriptRepo stores scripts and their immutable versions.
type ScriptRepo interface {
	CreateScript(ctx context.Context, s *Script) (*Script, error)
	GetScript(ctx context.Context, id string) (*Script, error)
	GetScriptByName(ctx context.Context, name string) (*Script, error)
	ListScripts(ctx context.Context) ([]*Script, error)
	// AddVersion appends the next monotonic version for a script, storing the
	// content hash and size; it returns the created version.
	AddVersion(ctx context.Context, scriptID, contentHash string, sizeBytes int64, createdBy string) (*ScriptVersion, error)
	GetVersion(ctx context.Context, scriptID string, version int) (*ScriptVersion, error)
	// SetVersionState transitions a version and maintains the script's current
	// pointer (publish sets it; withdraw of the current version falls back to
	// the prior published version, or 0).
	SetVersionState(ctx context.Context, scriptID string, version int, state ScriptVersionState) (*Script, error)
}

// ScriptBlobStore stores script bytes content-addressed by SHA-256 hash.
type ScriptBlobStore interface {
	PutScript(ctx context.Context, content []byte) (hash string, err error)
	GetScript(ctx context.Context, hash string) ([]byte, error)
}

// AssignmentRepo stores assignments and resolves a host's pending set.
type AssignmentRepo interface {
	CreateAssignment(ctx context.Context, a *Assignment) (*Assignment, error)
	GetAssignment(ctx context.Context, id string) (*Assignment, error)
	ListAssignments(ctx context.Context, scriptID string) ([]*Assignment, error)
	RevokeAssignment(ctx context.Context, id string) error
	// ListActiveForHost returns every non-revoked assignment targeting the
	// machine directly or via a group it belongs to.
	ListActiveForHost(ctx context.Context, machineID string) ([]*Assignment, error)
}

// HostGroupRepo stores static, named machine sets targetable by assignments.
type HostGroupRepo interface {
	CreateGroup(ctx context.Context, name string, memberMachineIDs []string) (*HostGroup, error)
	GetGroup(ctx context.Context, id string) (*HostGroup, error)
	ListGroups(ctx context.Context) ([]*HostGroup, error)
	// SetGroupMembers replaces a group's membership, returning the updated group.
	SetGroupMembers(ctx context.Context, id string, memberMachineIDs []string) (*HostGroup, error)
}

// ExecutionFilter narrows an execution listing; empty fields match all.
type ExecutionFilter struct {
	MachineID string
	ScriptID  string
	Outcome   ExecutionOutcome
}

// ExecutionRecorder records runs and answers the audit queries.
type ExecutionRecorder interface {
	// RecordExecution upserts one execution keyed by (assignment, machine,
	// version); a terminal row is never overwritten by a later report
	// (idempotent, FR-018).
	RecordExecution(ctx context.Context, e *Execution) (*Execution, error)
	// GetExecution returns the row for (assignment, machine, version), or
	// ErrEntityNotFound.
	GetExecution(ctx context.Context, assignmentID, machineID string, version int) (*Execution, error)
	ListExecutions(ctx context.Context, f ExecutionFilter) ([]*Execution, error)
	// SweepTimedOut marks still-running rows created before cutoff as
	// timed_out, returning how many it changed (FR-013).
	SweepTimedOut(ctx context.Context, cutoff time.Time) (int, error)
}
