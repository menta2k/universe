package biz

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	blobs       ScriptBlobStore
	machines    MachineRepo
	maxBytes    int64
	log         *slog.Logger
}

// NewScriptUsecase wires the script repositories and blob store.
func NewScriptUsecase(scripts ScriptRepo, assignments AssignmentRepo, executions ExecutionRecorder,
	blobs ScriptBlobStore, machines MachineRepo, maxBytes int64, log *slog.Logger) *ScriptUsecase {
	return &ScriptUsecase{
		scripts: scripts, assignments: assignments, executions: executions,
		blobs: blobs, machines: machines, maxBytes: maxBytes, log: log,
	}
}

// errNotDeliverable marks an assignment that resolves to no deliverable
// version right now (draft-only / withdrawn); it is skipped silently.
var errNotDeliverable = errors.New("no deliverable version")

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

// errNotImplemented marks a host-channel method whose body lands in US1.
var errNotImplemented = errors.New("not implemented")

// FetchScript returns the verified bytes (and their content hash) of a version
// the host is authorized for. Implemented in US1 (T018/T019).
func (u *ScriptUsecase) FetchScript(ctx context.Context, machineID, name string, version int) ([]byte, string, error) {
	return nil, "", errNotImplemented
}

// ReportResult records one run reported by a host. Implemented in US1 (T020).
func (u *ScriptUsecase) ReportResult(ctx context.Context, machineID string, r RunResult) (*Execution, error) {
	return nil, errNotImplemented
}
