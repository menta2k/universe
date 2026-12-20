package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/menta2k/universe/backend/api/netboot/v1"
	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/netboot/autoinstall"
	"github.com/menta2k/universe/backend/internal/netboot/cloudimage"
	"github.com/menta2k/universe/backend/internal/netboot/ignition"
	"github.com/menta2k/universe/backend/internal/server"
)

type ProfileService struct {
	v1.UnimplementedProfileServiceServer
	profiles *biz.ProfileUsecase
	machines *biz.MachineUsecase
	// Flatcar preview context (nil versions: every preview warns that no
	// boot files are stored).
	versions  biz.FlatcarVersionSource
	bootURL   string
	verifyURL string
	// 003: the internal update server and the Compose pin lookup.
	updateURL   string
	composePins ComposePins
	// 004: the cloud images that are ready to install.
	images biz.CloudImageCatalog
}

// WithCloudImagePreview lets previews tell whether an image is ready.
func (s *ProfileService) WithCloudImagePreview(images biz.CloudImageCatalog) *ProfileService {
	s.images = images
	return s
}

// ComposePins looks up the pinned hash of a Compose version.
type ComposePins interface {
	ComposePin(ctx context.Context, version string) (string, error)
}

// WithLifecyclePreview supplies the 003 preview context.
func (s *ProfileService) WithLifecyclePreview(updateURL string, pins ComposePins) *ProfileService {
	s.updateURL, s.composePins = updateURL, pins
	return s
}

// composePin returns p's pinned Compose hash, or "" (the preview warns).
func (s *ProfileService) composePin(ctx context.Context, p *biz.Profile) string {
	if p.ComposeVersion == "" || s.composePins == nil {
		return ""
	}
	pin, err := s.composePins.ComposePin(ctx, p.ComposeVersion)
	if err != nil {
		return ""
	}
	return pin
}

func NewProfileService(profiles *biz.ProfileUsecase, machines *biz.MachineUsecase) *ProfileService {
	return &ProfileService{profiles: profiles, machines: machines}
}

// WithFlatcarPreview supplies what a Flatcar preview needs: the stored
// versions and the boot/verify base URLs the rendered config would use.
func (s *ProfileService) WithFlatcarPreview(versions biz.FlatcarVersionSource, bootURL, verifyURL string) *ProfileService {
	s.versions, s.bootURL, s.verifyURL = versions, bootURL, verifyURL
	return s
}

func mapProfileErr(err error) error {
	if errors.Is(err, biz.ErrProfileInUse) {
		return server.ErrConflict("profile is assigned to one or more machines")
	}
	return mapErr(err)
}

func toProfileReply(p *biz.Profile) *v1.Profile {
	storage, _ := json.Marshal(p.StorageLayout)
	network, _ := json.Marshal(p.NetworkConfig)
	if p.NetworkConfig == nil {
		network = []byte("{}")
	}
	// #nosec G115 -- version is a small monotonic counter
	return &v1.Profile{
		Id: p.ID, Name: p.Name, Version: int32(p.Version),
		UbuntuRelease: string(p.UbuntuRelease),
		OsFamily:      string(p.OSFamily), Release: p.Release,
		FlatcarVersion: p.FlatcarVersion, InstallDisk: p.InstallDisk,
		FirewallAllow: p.FirewallAllow, ButaneExtra: p.ButaneExtra,
		StorageLayout: string(storage), NetworkConfig: string(network),
		Packages: p.Packages, SshAuthorizedKeys: p.SSHAuthorizedKeys,
		UserDataTemplate: p.UserDataTemplate, LateCommands: p.LateCommands,
		KernelCmdlineExtra: p.KernelCmdlineExtra,
		KeyboardLayout:     p.KeyboardLayout, KeyboardVariant: p.KeyboardVariant,
		Locale: p.Locale, Timezone: p.Timezone,
		InstallUsername: p.InstallUsername, HasPassword: p.InstallPasswordHash != "",
		DefaultDns: p.DefaultDNS,
		CreatedAt:  timestamppb.New(p.CreatedAt), UpdatedAt: timestamppb.New(p.UpdatedAt),
		AssignedMachines: p.AssignedMachines,
		// 003 lifecycle (empty for ubuntu).
		UpdateSource: string(p.UpdateSource), UpdateGroup: p.UpdateGroup,
		RebootStrategy: string(p.RebootStrategy), WindowStart: p.WindowStart, WindowLength: p.WindowLength,
		DataDiskEnabled: p.DataDiskEnabled, DataFs: string(p.DataFS),
		ComposeVersion: p.ComposeVersion, ComposeStacks: p.ComposeStacks,
		CloudImageVersion: p.CloudImageVersion, DataMount: p.DataMount, GuestAgent: p.GuestAgent,
	}
}

// parseInput converts a proto ProfileInput into a validated biz.ProfileInput.
func parseInput(in *v1.ProfileInput) (biz.ProfileInput, error) {
	out := biz.ProfileInput{
		Name: in.GetName(), UbuntuRelease: biz.UbuntuRelease(in.GetUbuntuRelease()),
		OSFamily: biz.OSFamily(in.GetOsFamily()), Release: in.GetRelease(),
		FlatcarVersion: in.GetFlatcarVersion(), InstallDisk: in.GetInstallDisk(),
		FirewallAllow: in.GetFirewallAllow(), ButaneExtra: in.GetButaneExtra(),
		Packages: in.GetPackages(), SSHAuthorizedKeys: in.GetSshAuthorizedKeys(),
		UserDataTemplate: in.GetUserDataTemplate(), LateCommands: in.GetLateCommands(),
		KernelCmdlineExtra: in.GetKernelCmdlineExtra(),
		KeyboardLayout:     in.GetKeyboardLayout(), KeyboardVariant: in.GetKeyboardVariant(),
		Locale: in.GetLocale(), Timezone: in.GetTimezone(),
		InstallUsername: in.GetInstallUsername(),
		Password:        in.GetPassword(), ClearPassword: in.GetClearPassword(),
		DefaultDNS:   in.GetDefaultDns(),
		UpdateSource: biz.UpdateSource(in.GetUpdateSource()), UpdateGroup: in.GetUpdateGroup(),
		RebootStrategy: biz.RebootStrategy(in.GetRebootStrategy()),
		WindowStart:    in.GetWindowStart(), WindowLength: in.GetWindowLength(),
		DataDiskEnabled: in.GetDataDiskEnabled(), DataFS: biz.DataFS(in.GetDataFs()),
		ComposeVersion: in.GetComposeVersion(), ComposeStacks: in.GetComposeStacks(),
		CloudImageVersion: in.GetCloudImageVersion(), DataMount: in.GetDataMount(), GuestAgent: in.GuestAgent,
	}
	if s := in.GetStorageLayout(); s != "" {
		if err := json.Unmarshal([]byte(s), &out.StorageLayout); err != nil {
			return out, server.ErrValidation("invalid storage_layout JSON",
				map[string]string{"storage_layout": err.Error()})
		}
	}
	if n := in.GetNetworkConfig(); n != "" && n != "{}" {
		if err := json.Unmarshal([]byte(n), &out.NetworkConfig); err != nil {
			return out, server.ErrValidation("invalid network_config JSON",
				map[string]string{"network_config": err.Error()})
		}
	}
	return out, nil
}

func (s *ProfileService) ListProfiles(ctx context.Context, req *v1.PageRequest) (*v1.ListProfilesReply, error) {
	page, size := pageParams(req)
	profiles, total, err := s.profiles.List(ctx, page, size)
	if err != nil {
		return nil, mapProfileErr(err)
	}
	reply := &v1.ListProfilesReply{Meta: pageMeta(total, page, size)}
	for _, p := range profiles {
		reply.Profiles = append(reply.Profiles, toProfileReply(p))
	}
	return reply, nil
}

func (s *ProfileService) GetProfile(ctx context.Context, req *v1.GetProfileRequest) (*v1.Profile, error) {
	p, err := s.profiles.Get(ctx, req.GetId())
	if err != nil {
		return nil, mapProfileErr(err)
	}
	return toProfileReply(p), nil
}

func (s *ProfileService) CreateProfile(ctx context.Context, req *v1.ProfileInput) (*v1.Profile, error) {
	in, err := parseInput(req)
	if err != nil {
		return nil, err
	}
	p, err := s.profiles.Create(ctx, in)
	if err != nil {
		return nil, mapProfileErr(err)
	}
	return toProfileReply(p), nil
}

func (s *ProfileService) UpdateProfile(ctx context.Context, req *v1.UpdateProfileRequest) (*v1.Profile, error) {
	in, err := parseInput(req.GetProfile())
	if err != nil {
		return nil, err
	}
	p, err := s.profiles.Update(ctx, req.GetId(), in)
	if err != nil {
		return nil, mapProfileErr(err)
	}
	return toProfileReply(p), nil
}

func (s *ProfileService) CloneProfile(ctx context.Context, req *v1.CloneProfileRequest) (*v1.Profile, error) {
	p, err := s.profiles.Clone(ctx, req.GetId(), req.GetNewName(), biz.OSFamily(req.GetOsFamily()))
	if err != nil {
		return nil, mapProfileErr(err)
	}
	return toProfileReply(p), nil
}

func (s *ProfileService) DeleteProfile(ctx context.Context, req *v1.GetProfileRequest) (*emptypb.Empty, error) {
	if err := s.profiles.Delete(ctx, req.GetId()); err != nil {
		return nil, mapProfileErr(err)
	}
	return &emptypb.Empty{}, nil
}

func (s *ProfileService) PreviewProfile(ctx context.Context, req *v1.PreviewProfileRequest) (*v1.PreviewProfileReply, error) {
	p, err := s.profiles.Get(ctx, req.GetId())
	if err != nil {
		return nil, mapProfileErr(err)
	}
	var machine *biz.Machine
	if req.GetMachineId() != "" {
		machine, err = s.machines.Get(ctx, req.GetMachineId())
		if err != nil {
			return nil, mapErr(err)
		}
	}
	switch p.OSFamily {
	case biz.OSFlatcar:
		return s.previewFlatcar(ctx, machine, p)
	case biz.OSUbuntuCloud:
		return s.previewCloudImage(ctx, machine, p)
	case biz.OSUbuntu, "":
	default:
		return nil, server.ErrValidation("preview is not available",
			map[string]string{"os_family": "is not supported"})
	}
	userData, cmdline, err := autoinstall.PreviewRedacted(machine, p)
	if err != nil {
		return nil, server.ErrValidation("profile does not render to a valid document",
			map[string]string{"user_data_template": err.Error()})
	}
	return &v1.PreviewProfileReply{UserData: userData, Cmdline: cmdline}, nil
}

func (s *ProfileService) previewFlatcar(ctx context.Context, machine *biz.Machine, p *biz.Profile) (*v1.PreviewProfileReply, error) {
	version := ""
	if s.versions != nil {
		v, err := biz.ResolveFlatcarVersion(ctx, s.versions, p)
		if err != nil && !errors.Is(err, biz.ErrNoFlatcarFiles) {
			return nil, mapErr(err)
		}
		version = v
	}
	res, err := ignition.Preview(ignition.PreviewInput{
		Machine: machine, Profile: p, BootURL: s.bootURL, VerifyURL: s.verifyURL, FlatcarVersion: version,
		UpdateServerURL: s.updateURL, ComposeSHA256: s.composePin(ctx, p),
	})
	if err != nil {
		return nil, server.ErrValidation("profile does not render to a valid document",
			map[string]string{"butane_extra": err.Error()})
	}
	return &v1.PreviewProfileReply{UserData: res.Config, Cmdline: res.Cmdline, Warnings: res.Warnings}, nil
}

func (s *ProfileService) previewCloudImage(ctx context.Context, machine *biz.Machine, p *biz.Profile) (*v1.PreviewProfileReply, error) {
	var ready []string
	if s.images != nil {
		var err error
		if ready, err = s.images.ReadyCloudImages(ctx, p.Release); err != nil {
			return nil, mapErr(err)
		}
	}
	res, err := cloudimage.Preview(cloudimage.PreviewInput{
		Machine: machine, Profile: p, BootURL: s.bootURL,
		ImageReady: len(ready) > 0 && (p.CloudImageVersion == "" || slices.Contains(ready, p.CloudImageVersion)),
	})
	if err != nil {
		return nil, server.ErrValidation("profile does not render to a valid document",
			map[string]string{"profile": err.Error()})
	}
	return &v1.PreviewProfileReply{UserData: res.UserData, NetworkConfig: res.NetworkConfig, MetaData: res.MetaData,
		Cmdline: res.Cmdline, Warnings: res.Warnings}, nil
}
