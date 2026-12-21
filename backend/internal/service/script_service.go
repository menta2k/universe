package service

import (
	"context"
	"errors"
	"strconv"
	"time"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	khttp "github.com/go-kratos/kratos/v2/transport/http"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/server"
)

// ScriptService exposes the operator-facing script repository API (005). It is
// registered as plain Kratos routes (no proto) and reuses the server's
// {success,data,error} envelope encoder; each handler runs the server
// middleware chain (auth + audit) via ctx.Middleware.
type ScriptService struct {
	scripts *biz.ScriptUsecase
}

func NewScriptService(scripts *biz.ScriptUsecase) *ScriptService {
	return &ScriptService{scripts: scripts}
}

// RegisterHTTP wires the script routes onto the admin HTTP server. Intended to
// be passed to server.NewHTTPServer as a registrar.
func (s *ScriptService) RegisterHTTP(srv *khttp.Server) {
	r := srv.Route("/")
	r.POST("/api/v1/scripts", s.handle(201, s.create))
	r.GET("/api/v1/scripts", s.handle(200, s.list))
	r.GET("/api/v1/scripts/{id}", s.handle(200, s.get))
	r.PUT("/api/v1/scripts/{id}", s.handle(200, s.saveVersion))
	r.GET("/api/v1/scripts/{id}/versions/{version}", s.handle(200, s.getVersion))
	r.POST("/api/v1/scripts/{id}/versions/{version}/publish", s.handle(200, s.publish))
	r.POST("/api/v1/scripts/{id}/versions/{version}/withdraw", s.handle(200, s.withdraw))
	r.POST("/api/v1/scripts/{id}/assignments", s.handle(201, s.assign))
	r.GET("/api/v1/scripts/{id}/assignments", s.handle(200, s.listAssignments))
	r.DELETE("/api/v1/scripts/{id}/assignments/{aid}", s.handle(200, s.revoke))
	r.GET("/api/v1/executions", s.handle(200, s.listExecutions))
	r.GET("/api/v1/machines/{id}/executions", s.handle(200, s.machineExecutions))
	r.POST("/api/v1/host-groups", s.handle(201, s.createGroup))
	r.GET("/api/v1/host-groups", s.handle(200, s.listGroups))
	r.PUT("/api/v1/host-groups/{id}/members", s.handle(200, s.setGroupMembers))
}

// handlerFn does the work; it runs after auth, with the operator in ctx.
type handlerFn func(ctx context.Context, op *biz.Operator, c khttp.Context) (any, error)

// handle wraps a handler so it runs the server middleware chain (auth + audit),
// requires an authenticated operator, maps domain errors to the typed API
// errors, and writes the success envelope with the given status code.
func (s *ScriptService) handle(code int, fn handlerFn) func(khttp.Context) error {
	return func(c khttp.Context) error {
		h := c.Middleware(func(reqCtx context.Context, _ any) (any, error) {
			op, ok := server.OperatorFromContext(reqCtx)
			if !ok {
				return nil, server.ErrUnauthenticated()
			}
			return fn(reqCtx, op, c)
		})
		out, err := h(c, nil)
		if err != nil {
			return mapScriptErr(err)
		}
		return c.Result(code, out)
	}
}

// mapErr converts domain errors to the typed API errors the envelope expects.
func mapScriptErr(err error) error {
	var ve *biz.ValidationError
	switch {
	case errors.As(err, &ve):
		return server.ErrValidation("validation failed", ve.Fields)
	case errors.Is(err, biz.ErrEntityNotFound):
		return server.ErrNotFound("script")
	case errors.Is(err, biz.ErrNotPublishable):
		return server.ErrConflict("version is not a draft and cannot be published")
	case errors.Is(err, biz.ErrNotWithdrawable):
		return server.ErrConflict("version is not published and cannot be withdrawn")
	default:
		var ke *kerrors.Error
		if errors.As(err, &ke) {
			return ke
		}
		return err // 500 via ErrorEncoder
	}
}

// --- request/response DTOs (snake_case to match frontend/src/api/types.ts) ---

type createScriptReq struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Content     string `json:"content"`
}

type saveVersionReq struct {
	Content string `json:"content"`
}

type createGroupReq struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

type setMembersReq struct {
	Members []string `json:"members"`
}

type hostGroupDTO struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Members   []string  `json:"members"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type createAssignmentReq struct {
	TargetKind    string `json:"target_kind"`
	TargetID      string `json:"target_id"`
	VersionMode   string `json:"version_mode"`
	PinnedVersion int    `json:"pinned_version"`
	RerunRule     string `json:"rerun_rule"`
}

type versionDTO struct {
	Version     int        `json:"version"`
	State       string     `json:"state"`
	ContentHash string     `json:"content_hash"`
	SizeBytes   int64      `json:"size_bytes"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	PublishedAt *time.Time `json:"published_at"`
	WithdrawnAt *time.Time `json:"withdrawn_at"`
}

type scriptDTO struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Description    string       `json:"description"`
	Owner          string       `json:"owner"`
	CurrentVersion int          `json:"current_version"`
	Versions       []versionDTO `json:"versions"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
}

type assignmentDTO struct {
	ID            string     `json:"id"`
	ScriptID      string     `json:"script_id"`
	TargetKind    string     `json:"target_kind"`
	TargetID      string     `json:"target_id"`
	VersionMode   string     `json:"version_mode"`
	PinnedVersion *int       `json:"pinned_version"`
	RerunRule     string     `json:"rerun_rule"`
	CreatedAt     time.Time  `json:"created_at"`
	RevokedAt     *time.Time `json:"revoked_at"`
}

type executionDTO struct {
	ID            string     `json:"id"`
	AssignmentID  string     `json:"assignment_id"`
	MachineID     string     `json:"machine_id"`
	ScriptID      string     `json:"script_id"`
	ScriptName    string     `json:"script_name"`
	Version       int        `json:"version"`
	ContentHash   string     `json:"content_hash"`
	Outcome       string     `json:"outcome"`
	ExitStatus    *int       `json:"exit_status"`
	OutputExcerpt string     `json:"output_excerpt"`
	StartedAt     *time.Time `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at"`
	ReportedAt    *time.Time `json:"reported_at"`
	CreatedAt     time.Time  `json:"created_at"`
}

func toScriptDTO(s *biz.Script) scriptDTO {
	versions := make([]versionDTO, 0, len(s.Versions))
	for _, v := range s.Versions {
		versions = append(versions, versionDTO{
			Version: v.Version, State: string(v.State), ContentHash: v.ContentHash,
			SizeBytes: v.SizeBytes, CreatedBy: v.CreatedBy, CreatedAt: v.CreatedAt,
			PublishedAt: v.PublishedAt, WithdrawnAt: v.WithdrawnAt,
		})
	}
	return scriptDTO{
		ID: s.ID, Name: s.Name, Description: s.Description, Owner: s.Owner,
		CurrentVersion: s.CurrentVersion, Versions: versions,
		CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
	}
}

func toAssignmentDTO(a *biz.Assignment) assignmentDTO {
	var pinned *int
	if a.VersionMode == biz.VersionPinned {
		v := a.PinnedVersion
		pinned = &v
	}
	return assignmentDTO{
		ID: a.ID, ScriptID: a.ScriptID, TargetKind: string(a.TargetKind), TargetID: a.TargetID,
		VersionMode: string(a.VersionMode), PinnedVersion: pinned, RerunRule: string(a.RerunRule),
		CreatedAt: a.CreatedAt, RevokedAt: a.RevokedAt,
	}
}

func toExecutionDTO(e *biz.Execution) executionDTO {
	return executionDTO{
		ID: e.ID, AssignmentID: e.AssignmentID, MachineID: e.MachineID, ScriptID: e.ScriptID,
		ScriptName: e.ScriptName, Version: e.Version, ContentHash: e.ContentHash,
		Outcome: string(e.Outcome), ExitStatus: e.ExitStatus, OutputExcerpt: e.OutputExcerpt,
		StartedAt: e.StartedAt, FinishedAt: e.FinishedAt, ReportedAt: e.ReportedAt, CreatedAt: e.CreatedAt,
	}
}

// --- handlers ---

func (s *ScriptService) create(ctx context.Context, op *biz.Operator, c khttp.Context) (any, error) {
	var req createScriptReq
	if err := c.Bind(&req); err != nil {
		return nil, server.ErrValidation("invalid request body", map[string]string{"body": err.Error()})
	}
	script, err := s.scripts.CreateScript(ctx, req.Name, req.Description, []byte(req.Content), op.ID)
	if err != nil {
		return nil, err
	}
	return toScriptDTO(script), nil
}

func (s *ScriptService) list(ctx context.Context, _ *biz.Operator, _ khttp.Context) (any, error) {
	scripts, err := s.scripts.ListScripts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]scriptDTO, 0, len(scripts))
	for _, sc := range scripts {
		out = append(out, toScriptDTO(sc))
	}
	return out, nil
}

func (s *ScriptService) get(ctx context.Context, _ *biz.Operator, c khttp.Context) (any, error) {
	script, err := s.scripts.GetScript(ctx, c.Vars().Get("id"))
	if err != nil {
		return nil, err
	}
	return toScriptDTO(script), nil
}

func (s *ScriptService) saveVersion(ctx context.Context, op *biz.Operator, c khttp.Context) (any, error) {
	var req saveVersionReq
	if err := c.Bind(&req); err != nil {
		return nil, server.ErrValidation("invalid request body", map[string]string{"body": err.Error()})
	}
	script, err := s.scripts.SaveVersion(ctx, c.Vars().Get("id"), []byte(req.Content), op.ID)
	if err != nil {
		return nil, err
	}
	return toScriptDTO(script), nil
}

func (s *ScriptService) getVersion(ctx context.Context, _ *biz.Operator, c khttp.Context) (any, error) {
	version, err := strconv.Atoi(c.Vars().Get("version"))
	if err != nil {
		return nil, server.ErrNotFound("version")
	}
	v, body, err := s.scripts.GetVersionContent(ctx, c.Vars().Get("id"), version)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"version": v.Version, "state": string(v.State), "content_hash": v.ContentHash,
		"content": string(body),
	}, nil
}

func (s *ScriptService) publish(ctx context.Context, _ *biz.Operator, c khttp.Context) (any, error) {
	return s.transition(ctx, c, s.scripts.PublishVersion)
}

func (s *ScriptService) withdraw(ctx context.Context, _ *biz.Operator, c khttp.Context) (any, error) {
	return s.transition(ctx, c, s.scripts.WithdrawVersion)
}

func (s *ScriptService) transition(ctx context.Context, c khttp.Context,
	fn func(context.Context, string, int) (*biz.Script, error)) (any, error) {
	version, err := strconv.Atoi(c.Vars().Get("version"))
	if err != nil {
		return nil, server.ErrNotFound("version")
	}
	script, err := fn(ctx, c.Vars().Get("id"), version)
	if err != nil {
		return nil, err
	}
	return toScriptDTO(script), nil
}

func (s *ScriptService) assign(ctx context.Context, op *biz.Operator, c khttp.Context) (any, error) {
	var req createAssignmentReq
	if err := c.Bind(&req); err != nil {
		return nil, server.ErrValidation("invalid request body", map[string]string{"body": err.Error()})
	}
	a, err := s.scripts.Assign(ctx, c.Vars().Get("id"), biz.AssignmentInput{
		TargetKind: biz.TargetKind(req.TargetKind), TargetID: req.TargetID,
		VersionMode: biz.VersionMode(req.VersionMode), PinnedVersion: req.PinnedVersion,
		RerunRule: biz.RerunRule(req.RerunRule),
	}, op.ID)
	if err != nil {
		return nil, err
	}
	return toAssignmentDTO(a), nil
}

func (s *ScriptService) listAssignments(ctx context.Context, _ *biz.Operator, c khttp.Context) (any, error) {
	as, err := s.scripts.ListAssignments(ctx, c.Vars().Get("id"))
	if err != nil {
		return nil, err
	}
	out := make([]assignmentDTO, 0, len(as))
	for _, a := range as {
		out = append(out, toAssignmentDTO(a))
	}
	return out, nil
}

func (s *ScriptService) revoke(ctx context.Context, _ *biz.Operator, c khttp.Context) (any, error) {
	if err := s.scripts.RevokeAssignment(ctx, c.Vars().Get("id"), c.Vars().Get("aid")); err != nil {
		return nil, err
	}
	return nil, nil
}

func (s *ScriptService) listExecutions(ctx context.Context, _ *biz.Operator, c khttp.Context) (any, error) {
	return s.executions(ctx, biz.ExecutionFilter{
		MachineID: c.Query().Get("machine_id"),
		ScriptID:  c.Query().Get("script_id"),
		Outcome:   biz.ExecutionOutcome(c.Query().Get("outcome")),
	})
}

func (s *ScriptService) machineExecutions(ctx context.Context, _ *biz.Operator, c khttp.Context) (any, error) {
	return s.executions(ctx, biz.ExecutionFilter{MachineID: c.Vars().Get("id")})
}

func toHostGroupDTO(g *biz.HostGroup) hostGroupDTO {
	members := g.MemberMachineIDs
	if members == nil {
		members = []string{}
	}
	return hostGroupDTO{
		ID: g.ID, Name: g.Name, Members: members,
		CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt,
	}
}

func (s *ScriptService) createGroup(ctx context.Context, _ *biz.Operator, c khttp.Context) (any, error) {
	var req createGroupReq
	if err := c.Bind(&req); err != nil {
		return nil, server.ErrValidation("invalid request body", map[string]string{"body": err.Error()})
	}
	g, err := s.scripts.CreateGroup(ctx, req.Name, req.Members)
	if err != nil {
		return nil, err
	}
	return toHostGroupDTO(g), nil
}

func (s *ScriptService) listGroups(ctx context.Context, _ *biz.Operator, _ khttp.Context) (any, error) {
	gs, err := s.scripts.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]hostGroupDTO, 0, len(gs))
	for _, g := range gs {
		out = append(out, toHostGroupDTO(g))
	}
	return out, nil
}

func (s *ScriptService) setGroupMembers(ctx context.Context, _ *biz.Operator, c khttp.Context) (any, error) {
	var req setMembersReq
	if err := c.Bind(&req); err != nil {
		return nil, server.ErrValidation("invalid request body", map[string]string{"body": err.Error()})
	}
	g, err := s.scripts.SetGroupMembers(ctx, c.Vars().Get("id"), req.Members)
	if err != nil {
		return nil, err
	}
	return toHostGroupDTO(g), nil
}

func (s *ScriptService) executions(ctx context.Context, f biz.ExecutionFilter) (any, error) {
	execs, err := s.scripts.ListExecutions(ctx, f)
	if err != nil {
		return nil, err
	}
	out := make([]executionDTO, 0, len(execs))
	for _, e := range execs {
		out = append(out, toExecutionDTO(e))
	}
	return out, nil
}
