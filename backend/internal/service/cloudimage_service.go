package service

import (
	"context"
	"mime/multipart"
	"net/http"

	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/menta2k/universe/backend/api/netboot/v1"
	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/server"
)

// FetchCloudImage mirrors an Ubuntu cloud image in the background.
func (s *ArtifactService) FetchCloudImage(ctx context.Context, req *v1.FetchCloudImageRequest) (*v1.FetchCloudImageReply, error) {
	operator := ""
	if op, ok := server.OperatorFromContext(ctx); ok {
		operator = op.ID
	}
	version, state, err := s.artifacts.FetchCloudImage(ctx, req.GetVersion(), operator)
	if err != nil {
		return nil, mapArtifactErr(err)
	}
	return &v1.FetchCloudImageReply{Version: version, State: state}, nil
}

// ListCloudImages returns the known images and their progress.
func (s *ArtifactService) ListCloudImages(ctx context.Context, _ *emptypb.Empty) (*v1.ListCloudImagesReply, error) {
	images, err := s.artifacts.ListCloudImages(ctx)
	if err != nil {
		return nil, mapArtifactErr(err)
	}
	reply := &v1.ListCloudImagesReply{}
	for _, c := range images {
		reply.Images = append(reply.Images, &v1.CloudImage{
			Release: c.Release, Version: c.Version, State: string(c.State), Error: c.Error,
			SizeBytes: c.SizeBytes, DiskBytes: c.DiskBytes, Source: string(c.Source), InUse: c.InUse,
			UpdatedAt: timestamppb.New(c.UpdatedAt),
		})
	}
	return reply, nil
}

// uploadCloudImage handles kind=cloud_image: "file" is the qcow2 image, "sums"
// is SHA256SUMS and "signature" is SHA256SUMS.gpg. The image is checked before
// the reply and prepared in the background.
func (s *ArtifactService) uploadCloudImage(w http.ResponseWriter, r *http.Request, file multipart.File) {
	in := biz.CloudImageUpload{Version: r.FormValue("version"), Image: file}
	if op, ok := server.OperatorFromContext(r.Context()); ok {
		in.UploadedBy = op.ID
	}
	var err error
	if in.Sums, err = readSmallPart(r, "sums"); err == nil {
		in.Signature, err = readSmallPart(r, "signature")
	}
	if err != nil {
		server.ErrorEncoder(w, r, server.ErrSignatureInvalid(err.Error()))
		return
	}
	state, err := s.artifacts.UploadCloudImage(r.Context(), in)
	if err != nil {
		server.ErrorEncoder(w, r, mapArtifactErr(err))
		return
	}
	_ = server.ResponseEncoder(w, r, &v1.FetchCloudImageReply{Version: in.Version, State: state})
}
