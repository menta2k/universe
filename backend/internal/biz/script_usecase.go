package biz

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"time"
)

// maxOutputExcerpt bounds the stored tail of a run's output.
const maxOutputExcerpt = 16 << 10

// PendingItem is one script a host should fetch, verify and run on this
// check-in. ContentHash is frozen at resolve time (FR-010): the host verifies
// the fetched bytes against it.
type PendingItem struct {
	AssignmentID string
	Name         string
	Version      int
	ContentHash  string
	RerunRule    RerunRule
}

// RunResult is a host's report of one run (host-channel contract).
type RunResult struct {
	AssignmentID  string
	Name          string
	Version       int
	ContentHash   string
	Outcome       ExecutionOutcome
	ExitStatus    *int
	OutputExcerpt string
	StartedAt     *time.Time
	FinishedAt    *time.Time
}

// ScriptUsecase holds the script-repository domain logic shared by the
// operator API (service layer) and the host-facing delivery channel (bootsrv).
type ScriptUsecase struct {
	scripts     ScriptRepo
	assignments AssignmentRepo
	executions  ExecutionRecorder
	groups      HostGroupRepo
	blobs       ScriptBlobStore
	machines    MachineRepo
	maxBytes    int64
	log         *slog.Logger
}

// NewScriptUsecase wires the script repositories and blob store.
func NewScriptUsecase(scripts ScriptRepo, assignments AssignmentRepo, executions ExecutionRecorder,
	groups HostGroupRepo, blobs ScriptBlobStore, machines MachineRepo, maxBytes int64, log *slog.Logger) *ScriptUsecase {
	return &ScriptUsecase{
		scripts: scripts, assignments: assignments, executions: executions,
		groups: groups, blobs: blobs, machines: machines, maxBytes: maxBytes, log: log,
	}
}

// errNotDeliverable marks an assignment that resolves to no deliverable
// version right now (draft-only / withdrawn); it is skipped silently.
var errNotDeliverable = errors.New("no deliverable version")

// Lifecycle conflict sentinels the service maps to HTTP 409.
var (
	ErrNotPublishable  = errors.New("version is not a draft")
	ErrNotWithdrawable = errors.New("version is not published")
)

// AssignmentInput is an operator's request to assign a script.
type AssignmentInput struct {
	TargetKind    TargetKind
	TargetID      string
	VersionMode   VersionMode
	PinnedVersion int
	RerunRule     RerunRule
}

// CreateScript stores a new script whose first version (the given content) is
// a draft. Name/description/content are validated at the boundary.
func (u *ScriptUsecase) CreateScript(ctx context.Context, name, description string, content []byte, by string) (*Script, error) {
	fields := map[string]string{}
	validateScriptMeta(name, description, fields)
	validateScriptContent(content, u.maxBytes, fields)
	if len(fields) > 0 {
		return nil, &ValidationError{Fields: fields}
	}
	hash, err := u.blobs.PutScript(ctx, content)
	if err != nil {
		return nil, err
	}
	s, err := u.scripts.CreateScript(ctx, &Script{Name: name, Description: description, Owner: by})
	if err != nil {
		return nil, err
	}
	if _, err := u.scripts.AddVersion(ctx, s.ID, hash, int64(len(content)), by); err != nil {
		return nil, err
	}
	return u.scripts.GetScript(ctx, s.ID)
}

// SaveVersion stores an edit as a new draft version (an existing version is
// never mutated).
func (u *ScriptUsecase) SaveVersion(ctx context.Context, id string, content []byte, by string) (*Script, error) {
	fields := map[string]string{}
	validateScriptContent(content, u.maxBytes, fields)
	if len(fields) > 0 {
		return nil, &ValidationError{Fields: fields}
	}
	if _, err := u.scripts.GetScript(ctx, id); err != nil {
		return nil, err
	}
	hash, err := u.blobs.PutScript(ctx, content)
	if err != nil {
		return nil, err
	}
	if _, err := u.scripts.AddVersion(ctx, id, hash, int64(len(content)), by); err != nil {
		return nil, err
	}
	return u.scripts.GetScript(ctx, id)
}

// PublishVersion transitions a draft version to published (and advances the
// script's current pointer). ErrNotPublishable if it is not a draft.
func (u *ScriptUsecase) PublishVersion(ctx context.Context, id string, version int) (*Script, error) {
	v, err := u.scripts.GetVersion(ctx, id, version)
	if err != nil {
		return nil, err
	}
	if !v.State.CanPublish() {
		return nil, ErrNotPublishable
	}
	return u.scripts.SetVersionState(ctx, id, version, ScriptPublished)
}

// WithdrawVersion transitions a published version to withdrawn (and recomputes
// the current pointer). ErrNotWithdrawable if it is not published.
func (u *ScriptUsecase) WithdrawVersion(ctx context.Context, id string, version int) (*Script, error) {
	v, err := u.scripts.GetVersion(ctx, id, version)
	if err != nil {
		return nil, err
	}
	if !v.State.CanWithdraw() {
		return nil, ErrNotWithdrawable
	}
	return u.scripts.SetVersionState(ctx, id, version, ScriptWithdrawn)
}

// ListScripts / GetScript surface scripts (with their versions) to operators.
func (u *ScriptUsecase) ListScripts(ctx context.Context) ([]*Script, error) {
	return u.scripts.ListScripts(ctx)
}

func (u *ScriptUsecase) GetScript(ctx context.Context, id string) (*Script, error) {
	return u.scripts.GetScript(ctx, id)
}

// GetVersionContent returns a version's metadata and its stored bytes.
func (u *ScriptUsecase) GetVersionContent(ctx context.Context, id string, version int) (*ScriptVersion, []byte, error) {
	v, err := u.scripts.GetVersion(ctx, id, version)
	if err != nil {
		return nil, nil, err
	}
	body, err := u.blobs.GetScript(ctx, v.ContentHash)
	if err != nil {
		return nil, nil, err
	}
	return v, body, nil
}

// Assign creates an assignment, validating the enum fields and that a pinned
// version exists and is published.
func (u *ScriptUsecase) Assign(ctx context.Context, scriptID string, in AssignmentInput, by string) (*Assignment, error) {
	a := &Assignment{
		ScriptID: scriptID, TargetKind: in.TargetKind, TargetID: in.TargetID,
		VersionMode: in.VersionMode, PinnedVersion: in.PinnedVersion, RerunRule: in.RerunRule,
		CreatedBy: by,
	}
	fields := map[string]string{}
	a.validate(fields)
	if len(fields) > 0 {
		return nil, &ValidationError{Fields: fields}
	}
	if _, err := u.scripts.GetScript(ctx, scriptID); err != nil {
		return nil, err
	}
	if err := u.checkTarget(ctx, a); err != nil {
		return nil, err
	}
	if a.VersionMode == VersionPinned {
		v, err := u.scripts.GetVersion(ctx, scriptID, a.PinnedVersion)
		if errors.Is(err, ErrEntityNotFound) {
			return nil, &ValidationError{Fields: map[string]string{"pinned_version": "no such version"}}
		}
		if err != nil {
			return nil, err
		}
		if v.State != ScriptPublished {
			return nil, &ValidationError{Fields: map[string]string{"pinned_version": "must be a published version"}}
		}
	}
	return u.assignments.CreateAssignment(ctx, a)
}

// targetIDRe matches the id of a machine or a host group.
var targetIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// checkTarget requires the assignment's machine or group to exist, so that a
// name or MAC typed instead of an id is a field error, not a database error.
func (u *ScriptUsecase) checkTarget(ctx context.Context, a *Assignment) error {
	what := "machine"
	if a.TargetKind == TargetGroup {
		what = "host group"
	}
	if !targetIDRe.MatchString(a.TargetID) {
		return &ValidationError{Fields: map[string]string{"target_id": "must be the id of a " + what}}
	}
	var err error
	if a.TargetKind == TargetGroup {
		_, err = u.groups.GetGroup(ctx, a.TargetID)
	} else {
		_, err = u.machines.GetByID(ctx, a.TargetID)
	}
	if errors.Is(err, ErrEntityNotFound) {
		return &ValidationError{Fields: map[string]string{"target_id": "no such " + what}}
	}
	return err
}

// ListAssignments / RevokeAssignment manage a script's assignments.
func (u *ScriptUsecase) ListAssignments(ctx context.Context, scriptID string) ([]*Assignment, error) {
	return u.assignments.ListAssignments(ctx, scriptID)
}

func (u *ScriptUsecase) RevokeAssignment(ctx context.Context, scriptID, assignmentID string) error {
	a, err := u.assignments.GetAssignment(ctx, assignmentID)
	if err != nil {
		return err
	}
	if a.ScriptID != scriptID {
		return ErrEntityNotFound
	}
	return u.assignments.RevokeAssignment(ctx, assignmentID)
}

// ListExecutions answers the operator audit queries (by host, by script, by
// outcome).
func (u *ScriptUsecase) ListExecutions(ctx context.Context, f ExecutionFilter) ([]*Execution, error) {
	return u.executions.ListExecutions(ctx, f)
}

// CreateGroup creates a static host group, validating its slug name.
func (u *ScriptUsecase) CreateGroup(ctx context.Context, name string, members []string) (*HostGroup, error) {
	if !ValidScriptName(name) {
		return nil, &ValidationError{Fields: map[string]string{"name": "must be a slug: lowercase letters, digits and dashes, 1-63 chars"}}
	}
	return u.groups.CreateGroup(ctx, name, members)
}

// ListGroups / GetGroup surface host groups to operators.
func (u *ScriptUsecase) ListGroups(ctx context.Context) ([]*HostGroup, error) {
	return u.groups.ListGroups(ctx)
}

func (u *ScriptUsecase) GetGroup(ctx context.Context, id string) (*HostGroup, error) {
	return u.groups.GetGroup(ctx, id)
}

// SetGroupMembers replaces a group's membership.
func (u *ScriptUsecase) SetGroupMembers(ctx context.Context, id string, members []string) (*HostGroup, error) {
	return u.groups.SetGroupMembers(ctx, id, members)
}

// resolveVersion returns the concrete, deliverable version for an assignment,
// or errNotDeliverable when nothing is currently deliverable.
func (u *ScriptUsecase) resolveVersion(ctx context.Context, a *Assignment, s *Script) (*ScriptVersion, error) {
	version := a.PinnedVersion
	if a.VersionMode == VersionCurrent {
		version = s.CurrentVersion
	}
	if version == 0 {
		return nil, errNotDeliverable
	}
	v, err := u.scripts.GetVersion(ctx, s.ID, version)
	if err != nil {
		if errors.Is(err, ErrEntityNotFound) {
			return nil, errNotDeliverable
		}
		return nil, err
	}
	if !v.State.Deliverable() {
		return nil, errNotDeliverable
	}
	return v, nil
}

// alreadyRan reports whether a terminal execution already exists that satisfies
// the assignment's rerun rule, so the item is not pending again.
func (u *ScriptUsecase) alreadyRan(ctx context.Context, a *Assignment, machineID string, version int) (bool, error) {
	_, err := u.executions.GetExecution(ctx, a.ID, machineID, version)
	switch {
	case errors.Is(err, ErrEntityNotFound):
		// For once (not per-version), any prior terminal run on this host for
		// this assignment also suppresses it.
		if a.RerunRule == RerunOnce {
			runs, lerr := u.executions.ListExecutions(ctx, ExecutionFilter{MachineID: machineID})
			if lerr != nil {
				return false, lerr
			}
			for _, r := range runs {
				if r.AssignmentID == a.ID && r.Outcome != ExecRunning {
					return true, nil
				}
			}
		}
		return false, nil
	case err != nil:
		return false, err
	default:
		// A row already exists for this exact (assignment, version): whether it
		// is still running or terminal, the item is not pending again — a stuck
		// 'running' row is reaped by the sweeper, never re-run here.
		return true, nil
	}
}

// PendingForHost resolves the host's pending script items (host-channel GET
// pending). Items whose assignment resolves to no deliverable version, or that
// already ran under the rerun rule, are omitted.
func (u *ScriptUsecase) PendingForHost(ctx context.Context, machineID string) ([]PendingItem, error) {
	assignments, err := u.assignments.ListActiveForHost(ctx, machineID)
	if err != nil {
		return nil, fmt.Errorf("list host assignments: %w", err)
	}
	var out []PendingItem
	for _, a := range assignments {
		s, err := u.scripts.GetScript(ctx, a.ScriptID)
		if err != nil {
			return nil, err
		}
		v, err := u.resolveVersion(ctx, a, s)
		if errors.Is(err, errNotDeliverable) {
			continue
		}
		if err != nil {
			return nil, err
		}
		ran, err := u.alreadyRan(ctx, a, machineID, v.Version)
		if err != nil {
			return nil, err
		}
		if ran {
			continue
		}
		out = append(out, PendingItem{
			AssignmentID: a.ID, Name: s.Name, Version: v.Version,
			ContentHash: v.ContentHash, RerunRule: a.RerunRule,
		})
	}
	return out, nil
}

// ErrScriptDenied marks a host request that is not authorized (not assigned,
// or the resolved version is draft/withdrawn). The caller answers 404.
var ErrScriptDenied = errors.New("script delivery denied")

// authorizingAssignment finds the non-revoked assignment that authorizes this
// host to run (scriptID, version), or (nil, nil) if none does.
func (u *ScriptUsecase) authorizingAssignment(ctx context.Context, machineID, scriptID string, version int, s *Script) (*Assignment, error) {
	active, err := u.assignments.ListActiveForHost(ctx, machineID)
	if err != nil {
		return nil, err
	}
	for _, a := range active {
		if a.ScriptID != scriptID {
			continue
		}
		resolved := a.PinnedVersion
		if a.VersionMode == VersionCurrent {
			resolved = s.CurrentVersion
		}
		if resolved == version {
			return a, nil
		}
	}
	return nil, nil
}

// FetchScript authorizes the host for (name, version), records that the run is
// in flight, and returns the verified bytes with their content hash. A request
// the host is not authorized for is denied (and, when an assignment exists,
// recorded as a denied execution — FR-016).
func (u *ScriptUsecase) FetchScript(ctx context.Context, machineID, name string, version int) ([]byte, string, error) {
	s, err := u.scripts.GetScriptByName(ctx, name)
	if err != nil {
		if errors.Is(err, ErrEntityNotFound) {
			return nil, "", ErrScriptDenied
		}
		return nil, "", err
	}
	a, err := u.authorizingAssignment(ctx, machineID, s.ID, version, s)
	if err != nil {
		return nil, "", err
	}
	if a == nil {
		return nil, "", ErrScriptDenied
	}
	v, err := u.scripts.GetVersion(ctx, s.ID, version)
	if err != nil {
		if errors.Is(err, ErrEntityNotFound) {
			return nil, "", ErrScriptDenied
		}
		return nil, "", err
	}
	if !v.State.Deliverable() {
		// Assigned, but the version is draft/withdrawn: record a denial.
		u.recordDenied(ctx, a, machineID, s, v)
		return nil, "", ErrScriptDenied
	}
	body, err := u.blobs.GetScript(ctx, v.ContentHash)
	if err != nil {
		return nil, "", fmt.Errorf("load script bytes: %w", err)
	}
	// Mark the run in flight so a host that fetches but never reports is swept
	// to timed_out, and a re-fetch does not double-run.
	now := time.Now()
	if _, err := u.executions.RecordExecution(ctx, &Execution{
		AssignmentID: a.ID, MachineID: machineID, ScriptID: s.ID, ScriptName: s.Name,
		Version: v.Version, ContentHash: v.ContentHash, Outcome: ExecRunning, StartedAt: &now,
	}); err != nil {
		return nil, "", fmt.Errorf("mark run in flight: %w", err)
	}
	return body, v.ContentHash, nil
}

// recordDenied records a terminal denied execution (best effort).
func (u *ScriptUsecase) recordDenied(ctx context.Context, a *Assignment, machineID string, s *Script, v *ScriptVersion) {
	now := time.Now()
	if _, err := u.executions.RecordExecution(ctx, &Execution{
		AssignmentID: a.ID, MachineID: machineID, ScriptID: s.ID, ScriptName: s.Name,
		Version: v.Version, ContentHash: v.ContentHash, Outcome: ExecDenied,
		StartedAt: &now, FinishedAt: &now, ReportedAt: &now,
	}); err != nil {
		u.log.Warn("record denied execution failed", "assignment", a.ID, "machine", machineID, "err", err)
	}
}

// ReportResult records one run reported by a host. The host may only report
// for an assignment that currently targets it; the reported outcome is
// normalized (a succeeded claim needs exit 0; integrity_failed stays terminal).
func (u *ScriptUsecase) ReportResult(ctx context.Context, machineID string, r RunResult) (*Execution, error) {
	a, err := u.assignments.GetAssignment(ctx, r.AssignmentID)
	if err != nil {
		return nil, err
	}
	s, err := u.scripts.GetScript(ctx, a.ScriptID)
	if err != nil {
		return nil, err
	}
	authorized, err := u.authorizingAssignment(ctx, machineID, a.ScriptID, r.Version, s)
	if err != nil {
		return nil, err
	}
	if authorized == nil || authorized.ID != a.ID {
		return nil, ErrScriptDenied
	}
	outcome := NormalizeReportedOutcome(r.Outcome, r.ExitStatus)
	excerpt := r.OutputExcerpt
	if len(excerpt) > maxOutputExcerpt {
		excerpt = excerpt[len(excerpt)-maxOutputExcerpt:]
	}
	now := time.Now()
	return u.executions.RecordExecution(ctx, &Execution{
		AssignmentID: a.ID, MachineID: machineID, ScriptID: a.ScriptID, ScriptName: s.Name,
		Version: r.Version, ContentHash: r.ContentHash, Outcome: outcome,
		ExitStatus: r.ExitStatus, OutputExcerpt: excerpt,
		StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, ReportedAt: &now,
	})
}
