package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"

	khttp "github.com/go-kratos/kratos/v2/transport/http"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/menta2k/universe/backend/api/netboot/v1"
	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/server"
)

// ArtifactService serves the proto RPCs (list/get/delete/transfers) and the
// multipart upload/replace HTTP endpoints (registered via RegisterMultipart).
type ArtifactService struct {
	v1.UnimplementedArtifactServiceServer
	artifacts *biz.ArtifactUsecase
	maxUpload int64
}

// NewArtifactService wires the usecase and the injected upload size cap used to
// bound multipart request bodies before they reach disk.
func NewArtifactService(artifacts *biz.ArtifactUsecase, maxUpload int64) *ArtifactService {
	return &ArtifactService{artifacts: artifacts, maxUpload: maxUpload}
}

// mapArtifactErr maps the in-use guard to 409 and defers to mapErr otherwise.
func mapArtifactErr(err error) error {
	if errors.Is(err, biz.ErrArtifactInUse) {
		return server.ErrConflict("artifact is referenced by a profile release set")
	}
	if errors.Is(err, biz.ErrSignatureInvalid) {
		return server.ErrSignatureInvalid(err.Error())
	}
	if errors.Is(err, biz.ErrPinMismatch) {
		// Pinned media reuse the SIGNATURE_INVALID reason (contracts).
		return server.ErrSignatureInvalid(err.Error())
	}
	if errors.Is(err, biz.ErrUpstreamUnavailable) {
		return server.ErrUpstreamUnavailable(err.Error())
	}
	return mapErr(err)
}

func toArtifactReply(a *biz.Artifact) *v1.BootArtifact {
	return &v1.BootArtifact{
		Id: a.ID, Kind: string(a.Kind), UbuntuRelease: string(a.UbuntuRelease),
		OsFamily: string(a.OSFamily), Release: a.Release, Version: a.Version,
		Filename: a.Filename, SizeBytes: a.SizeBytes, Sha256: a.SHA256,
		UploadedBy: a.UploadedBy,
		CreatedAt:  timestamppb.New(a.CreatedAt), UpdatedAt: timestamppb.New(a.UpdatedAt),
	}
}

func (s *ArtifactService) ListArtifacts(ctx context.Context, req *v1.PageRequest) (*v1.ListArtifactsReply, error) {
	page, size := pageParams(req)
	arts, total, err := s.artifacts.List(ctx, page, size)
	if err != nil {
		return nil, mapArtifactErr(err)
	}
	reply := &v1.ListArtifactsReply{Meta: pageMeta(total, page, size)}
	for _, a := range arts {
		reply.Artifacts = append(reply.Artifacts, toArtifactReply(a))
	}
	return reply, nil
}

func (s *ArtifactService) GetArtifact(ctx context.Context, req *v1.GetArtifactRequest) (*v1.BootArtifact, error) {
	a, err := s.artifacts.Get(ctx, req.GetId())
	if err != nil {
		return nil, mapArtifactErr(err)
	}
	return toArtifactReply(a), nil
}

func (s *ArtifactService) DeleteArtifact(ctx context.Context, req *v1.GetArtifactRequest) (*emptypb.Empty, error) {
	if err := s.artifacts.Delete(ctx, req.GetId()); err != nil {
		return nil, mapArtifactErr(err)
	}
	return &emptypb.Empty{}, nil
}

func (s *ArtifactService) ListTransfers(ctx context.Context, req *v1.ListTransfersRequest) (*v1.ListTransfersReply, error) {
	page, size := pageParams(req.GetPage())
	transfers, total, err := s.artifacts.ListTransfers(ctx, req.GetFilename(), page, size)
	if err != nil {
		return nil, mapArtifactErr(err)
	}
	reply := &v1.ListTransfersReply{Meta: pageMeta(total, page, size)}
	for _, t := range transfers {
		reply.Transfers = append(reply.Transfers, &v1.Transfer{
			Time: timestamppb.New(t.Time), ClientIp: t.ClientIP, Filename: t.Filename,
			BytesSent: t.BytesSent, Success: t.Success, Error: t.Error, Protocol: t.Protocol,
		})
	}
	return reply, nil
}

// RegisterMultipart mounts the multipart upload/replace endpoints on the Kratos
// HTTP server. Upload (POST) and Replace (PUT) share one handler: the artifact
// is keyed by filename, so the store upserts by filename regardless of {id}.
// It is intended to be passed to server.NewHTTPServer as a registrar.
func (s *ArtifactService) RegisterMultipart(srv *khttp.Server) {
	r := srv.Route("/")
	r.POST("/api/v1/artifacts", s.withMiddleware)
	r.PUT("/api/v1/artifacts/{id}", s.withMiddleware)
}

// withMiddleware runs the upload through the server's middleware chain
// (auth, audit, ...). Raw routes skip that chain unless invoked explicitly,
// which left uploads unauthenticated and unattributed.
func (s *ArtifactService) withMiddleware(ctx khttp.Context) error {
	h := ctx.Middleware(func(c context.Context, _ any) (any, error) {
		s.UploadHandler(ctx.Response(), ctx.Request().WithContext(c))
		return nil, nil
	})
	_, err := h(ctx, nil)
	return err
}

// UploadHandler parses a multipart form (fields: kind, ubuntu_release; file
// part: "file"), enforces the injected size cap, calls the usecase, and writes
// the standard {success,data:BootArtifact} envelope. Used for both create and
// replace since artifacts are keyed by filename.
func (s *ArtifactService) UploadHandler(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, s.maxUpload+bufferGraceBytes)
	if err := r.ParseMultipartForm(multipartMemoryBytes); err != nil {
		server.ErrorEncoder(w, r, server.ErrValidation("invalid multipart form",
			map[string]string{"file": err.Error()}))
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()

	file, header, err := r.FormFile("file")
	if err != nil {
		server.ErrorEncoder(w, r, server.ErrValidation("missing file part",
			map[string]string{"file": "a multipart 'file' part is required"}))
		return
	}
	defer func() { _ = file.Close() }()

	if biz.ArtifactKind(r.FormValue("kind")) == biz.ArtifactCloudImage {
		s.uploadCloudImage(w, r, file)
		return
	}
	if isPinnedKind(r.FormValue("kind")) {
		s.uploadPinned(w, r, file)
		return
	}
	switch biz.OSFamily(r.FormValue("os_family")) {
	case biz.OSFlatcar:
		s.uploadFlatcar(w, r, file)
		return
	case biz.OSUbuntu, "":
	default:
		server.ErrorEncoder(w, r, server.ErrValidation("unsupported upload",
			map[string]string{"os_family": "must be ubuntu or flatcar"}))
		return
	}

	in := biz.UploadInput{
		Kind:          biz.ArtifactKind(r.FormValue("kind")),
		UbuntuRelease: biz.UbuntuRelease(r.FormValue("ubuntu_release")),
		Filename:      header.Filename,
	}
	if op, ok := server.OperatorFromContext(r.Context()); ok {
		in.UploadedBy = op.ID
	}

	art, err := s.artifacts.Upload(r.Context(), in, file)
	if err != nil {
		server.ErrorEncoder(w, r, mapArtifactErr(err))
		return
	}
	_ = server.ResponseEncoder(w, r, toArtifactReply(art))
}

// uploadFlatcar handles os_family=flatcar uploads: the optional "signature"
// part is the detached OpenPGP signature of "file" (C3).
func (s *ArtifactService) uploadFlatcar(w http.ResponseWriter, r *http.Request, file multipart.File) {
	in := biz.FlatcarUploadInput{
		Kind:    biz.ArtifactKind(r.FormValue("kind")),
		Release: r.FormValue("release"),
		Version: r.FormValue("version"),
	}
	if op, ok := server.OperatorFromContext(r.Context()); ok {
		in.UploadedBy = op.ID
	}
	sig, err := readSmallPart(r, "signature")
	if err != nil {
		server.ErrorEncoder(w, r, server.ErrSignatureInvalid(err.Error()))
		return
	}
	art, err := s.artifacts.UploadFlatcar(r.Context(), in, file, sig)
	if err != nil {
		server.ErrorEncoder(w, r, mapArtifactErr(err))
		return
	}
	_ = server.ResponseEncoder(w, r, toArtifactReply(art))
}

// maxSignatureBytes bounds the signature part (real ones are < 1 KiB).
const maxSignatureBytes = 1 << 20

// readSmallPart returns a file part such as "signature", or nil when absent.
func readSmallPart(r *http.Request, name string) ([]byte, error) {
	f, _, err := r.FormFile(name)
	if errors.Is(err, http.ErrMissingFile) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s part: %w", name, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxSignatureBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s part: %w", name, err)
	}
	if len(b) > maxSignatureBytes {
		return nil, fmt.Errorf("%s part is too large", name)
	}
	return b, nil
}

// multipartMemoryBytes bounds the in-memory portion of a parsed multipart form;
// larger file parts spill to temp files. bufferGraceBytes lets the body reader
// admit the file up to the cap plus small field/boundary overhead so the store
// (not the transport) reports an over-size file as a clean validation error.
const (
	multipartMemoryBytes = 16 << 20 // 16 MiB
	bufferGraceBytes     = 1 << 20  // 1 MiB
)

// FetchFlatcar resolves a channel/version and downloads and verifies the set
// in the background; progress arrives as media_verify events.
func (s *ArtifactService) FetchFlatcar(ctx context.Context, req *v1.FetchFlatcarRequest) (*v1.FetchFlatcarReply, error) {
	operator := ""
	if op, ok := server.OperatorFromContext(ctx); ok {
		operator = op.ID
	}
	version, state, err := s.artifacts.FetchFlatcar(ctx, req.GetChannel(), req.GetVersion(), operator)
	if err != nil {
		return nil, mapArtifactErr(err)
	}
	return &v1.FetchFlatcarReply{Channel: req.GetChannel(), Version: version, State: state}, nil
}
