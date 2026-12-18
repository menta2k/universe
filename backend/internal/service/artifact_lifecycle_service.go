package service

import (
	"context"
	"mime/multipart"
	"net/http"

	"google.golang.org/protobuf/types/known/emptypb"

	v1 "github.com/menta2k/universe/backend/api/netboot/v1"
	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/server"
)

// FetchCompose checks a Compose version upstream and downloads it in the
// background; progress arrives as media_verify events (kind=compose_sysext).
func (s *ArtifactService) FetchCompose(ctx context.Context, req *v1.FetchComposeRequest) (*v1.FetchComposeReply, error) {
	sum, state, err := s.artifacts.FetchCompose(ctx, req.GetVersion(), operatorID(ctx))
	if err != nil {
		return nil, mapArtifactErr(err)
	}
	return &v1.FetchComposeReply{Version: req.GetVersion(), State: state, Sha256: sum}, nil
}

// DeleteComposePin forgets a Compose version's pin (409 while referenced).
func (s *ArtifactService) DeleteComposePin(ctx context.Context, req *v1.ComposePinRequest) (*emptypb.Empty, error) {
	if err := s.artifacts.DeleteComposePin(ctx, req.GetVersion()); err != nil {
		return nil, mapArtifactErr(err)
	}
	return &emptypb.Empty{}, nil
}

// GetUpdatePackage returns the values to register a mirrored update payload
// in Nebraska ("Add Package").
func (s *ArtifactService) GetUpdatePackage(ctx context.Context, req *v1.UpdatePackageRequest) (*v1.UpdatePackage, error) {
	p, err := s.artifacts.GetUpdatePackage(ctx, req.GetVersion())
	if err != nil {
		return nil, mapArtifactErr(err)
	}
	return &v1.UpdatePackage{Version: p.Version, Channel: p.Channel, Url: p.URL, Filename: p.Filename,
		Size: p.Size, Hash: p.Hash, Sha256: p.SHA256, Published: p.Published}, nil
}

// isPinnedKind reports whether an upload kind is a pinned, unsigned medium.
func isPinnedKind(kind string) bool {
	return kind == string(biz.ArtifactFlatcarUpdate) || kind == string(biz.ArtifactComposeSysext)
}

// uploadPinned handles kind=flatcar_update|compose_sysext uploads, which
// carry a declared "sha256" instead of a signature.
func (s *ArtifactService) uploadPinned(w http.ResponseWriter, r *http.Request, file multipart.File) {
	in := biz.PinnedUploadInput{
		Kind: biz.ArtifactKind(r.FormValue("kind")), Release: r.FormValue("release"),
		Version: r.FormValue("version"), SHA256: r.FormValue("sha256"), UploadedBy: operatorID(r.Context()),
	}
	art, err := s.artifacts.UploadPinned(r.Context(), in, file)
	if err != nil {
		server.ErrorEncoder(w, r, mapArtifactErr(err))
		return
	}
	_ = server.ResponseEncoder(w, r, toArtifactReply(art))
}

func operatorID(ctx context.Context) string {
	if op, ok := server.OperatorFromContext(ctx); ok {
		return op.ID
	}
	return ""
}
