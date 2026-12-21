package cloudimage

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"text/template"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/netboot/scriptrun"
	"github.com/menta2k/universe/backend/internal/netboot/shellkit"
)

//go:embed scripts/*.tmpl
var scriptFS embed.FS

var scriptTpl = template.Must(shellkit.Templates().ParseFS(scriptFS, "scripts/*.tmpl"))

const (
	installScriptPath = "/opt/netbootd/install.sh"
	stageDir          = "/opt/netbootd/files" // staged target files in the live system
	targetMount       = "/mnt"
	// Target paths (contracts §5).
	seedDir        = "/var/lib/cloud/seed/nocloud"
	userDataPath   = seedDir + "/user-data"
	metaDataPath   = seedDir + "/meta-data"
	networkCfgPath = seedDir + "/network-config"
	datasourcePath = "/etc/cloud/cloud.cfg.d/95-netbootd.cfg"
	// First-boot verification on the installed system (US2, research R12).
	verifyScriptPath = "/opt/netbootd/verify.sh"
	verifyEnvPath    = "/etc/netbootd/verify.env"
	verifyUnitPath   = "/etc/systemd/system/netbootd-verify.service"
	// First-boot commands (US6).
	commandsScriptPath = "/opt/netbootd/commands.sh"
	commandsUnitPath   = "/etc/systemd/system/netbootd-commands.service"
	commandsUnitName   = "netbootd-commands.service"
)

var (
	tokenRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
	baseURLRe = regexp.MustCompile(`^https?://(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.-]+)(:[0-9]{1,5})?(/[A-Za-z0-9._~/-]*)?$`)
	sha256Re  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// placed is a file install.sh writes onto the installed system, with its final
// path and mode (contracts §5).
type placed struct {
	Path    string
	Mode    int
	Content string
}

// InstallInput is everything the install document needs beyond the seed.
type InstallInput struct {
	Seed          Input  // SessionID, Machine, Profile
	BootURL       string // boot HTTP base, e.g. http://10.0.0.1:8082
	VerifyURL     string // base reachable from production networks; default BootURL
	Token         string // install token (this session)
	VerifyToken   string // first-boot verification token (research R12)
	ImageVersion  string // prepared image version
	ImageSHA256   string // sha256 of disk.raw.zst
	SupportID     string // support package set id; "" = none
	SupportSHA256 string // sha256 of the support tar, required with SupportID
	DiskBytes     int64  // smallest acceptable install disk
	DataWipe      bool   // this session consumed the machine's one-shot wipe flag
	// ScriptToken is the installed host's long-lived script-runner token (005);
	// when set, the runner is staged and its timer enabled. ScriptInterval is
	// the poll interval (zero uses the runner default).
	ScriptToken    string
	ScriptInterval time.Duration
}

func (in InstallInput) bootURL() string { return strings.TrimRight(in.BootURL, "/") }

func (in InstallInput) verifyBase() string {
	if in.VerifyURL == "" {
		return in.bootURL()
	}
	return strings.TrimRight(in.VerifyURL, "/")
}

func (in InstallInput) validate() error {
	if !baseURLRe.MatchString(in.BootURL) {
		return fmt.Errorf("invalid boot url %q", in.BootURL)
	}
	if in.VerifyURL != "" && !baseURLRe.MatchString(in.VerifyURL) {
		return fmt.Errorf("invalid verify url %q", in.VerifyURL)
	}
	if !tokenRe.MatchString(in.Token) {
		return errors.New("invalid install token")
	}
	if !tokenRe.MatchString(in.VerifyToken) {
		return errors.New("invalid verify token")
	}
	if !biz.ValidCloudImageVersion(in.ImageVersion) {
		return fmt.Errorf("invalid image version %q", in.ImageVersion)
	}
	if !sha256Re.MatchString(in.ImageSHA256) {
		return errors.New("invalid image sha256")
	}
	if in.SupportID != "" && !sha256Re.MatchString(in.SupportSHA256) {
		return errors.New("support set needs a sha256")
	}
	if in.DiskBytes <= 0 {
		return errors.New("disk_bytes must be positive")
	}
	return nil
}

// RenderInstall renders the install document: the seed and settings for the
// target are rendered and validated first, then staged inside the Ignition
// config that the live system applies. On any error the result is "".
func RenderInstall(in InstallInput) (string, error) {
	if err := in.validate(); err != nil {
		return "", fmt.Errorf("render cloud-image install: %w", err)
	}
	seed, err := RenderSeed(in.Seed)
	if err != nil {
		return "", fmt.Errorf("render cloud-image install: %w", err)
	}
	p := in.Seed.Profile
	files, err := hardening(p.FirewallAllow)
	if err != nil {
		return "", fmt.Errorf("render cloud-image install: %w", err)
	}
	verify, err := execScript("verify.sh.tmpl", in.verifyVars())
	if err != nil {
		return "", fmt.Errorf("render cloud-image install: %w", err)
	}
	// The installed system's first-boot verification runs verify.sh once from a
	// one-shot unit; verify.env carries the one-time token (research R12). The
	// unit is enabled on the target with the other units (installVars.Enable).
	placedFiles := append([]placed{
		{Path: userDataPath, Mode: 0o600, Content: seed.UserData},
		{Path: metaDataPath, Mode: 0o600, Content: seed.MetaData},
		{Path: networkCfgPath, Mode: 0o600, Content: seed.NetworkConfig},
		{Path: datasourcePath, Mode: 0o644, Content: "datasource_list: [NoCloud, None]\n"},
		{Path: verifyScriptPath, Mode: 0o700, Content: verify},
		{Path: verifyEnvPath, Mode: 0o600, Content: "NETBOOTD_VERIFY_URL=" + in.verifyBase() + "/boot/verify/" + in.VerifyToken + "\n"},
		{Path: verifyUnitPath, Mode: 0o644, Content: verifyUnit},
	}, files...)
	if in.dataDiskEnabled() {
		placedFiles = append(placedFiles, in.dataPlacedFiles()...)
	}
	if in.hasCommands() {
		cmds, err := execScript("commands.sh.tmpl", map[string]any{"Commands": in.Seed.Profile.LateCommands})
		if err != nil {
			return "", err
		}
		placedFiles = append(placedFiles,
			placed{Path: commandsScriptPath, Mode: 0o700, Content: cmds},
			placed{Path: commandsUnitPath, Mode: 0o644, Content: commandsUnit})
	}
	// Script repository runner (005): stage the four runner files so the
	// installed host polls for, verifies and runs its assigned scripts. The
	// runner reaches the boot server at the production-reachable base (the same
	// base first-boot verification posts to).
	if in.ScriptToken != "" {
		runnerFiles, err := scriptrun.Render(scriptrun.Input{
			BootURL: in.verifyBase(), Token: in.ScriptToken, Interval: in.ScriptInterval,
		})
		if err != nil {
			return "", fmt.Errorf("render cloud-image install: stage script runner: %w", err)
		}
		for _, f := range runnerFiles {
			placedFiles = append(placedFiles, placed{Path: f.Path, Mode: f.Mode, Content: f.Content})
		}
	}

	script, err := execScript("install.sh.tmpl", in.installVars(placedFiles))
	if err != nil {
		return "", err
	}
	docFiles := []file{newFile(installScriptPath, 0o700, script)}
	for i, pf := range placedFiles {
		docFiles = append(docFiles, newFile(stagePath(i), 0o600, pf.Content))
	}
	out, err := translate(butaneDoc{
		Storage: &storage{Files: docFiles},
		Systemd: &systemd{Units: []unit{{Name: "netbootd-install.service", Enabled: ptr(true), Contents: installUnit}}},
	})
	if err != nil {
		return "", fmt.Errorf("render cloud-image install: %w", err)
	}
	return out, nil
}

func stagePath(i int) string { return fmt.Sprintf("%s/%03d", stageDir, i) }

// installVars are the install.sh template values.
func (in InstallInput) installVars(placedFiles []placed) map[string]any {
	type ref struct {
		Index int
		Path  string
		Mode  string
	}
	refs := make([]ref, len(placedFiles))
	for i, pf := range placedFiles {
		refs[i] = ref{Index: i, Path: pf.Path, Mode: fmt.Sprintf("%04o", pf.Mode)}
	}
	enable := []string{"nftables.service", "netbootd-verify.service"}
	if in.Seed.Profile.GuestAgent {
		enable = append(enable, "qemu-guest-agent.service")
	}
	if in.dataDiskEnabled() {
		enable = append(enable, dataGrowUnitName)
	}
	if in.hasCommands() {
		enable = append(enable, commandsUnitName)
	}
	if in.ScriptToken != "" {
		enable = append(enable, scriptrun.TimerName)
	}
	v := map[string]any{
		"ReportURL":         in.bootURL() + "/boot/report/" + in.Token,
		"InstallDisk":       in.Seed.Profile.InstallDisk,
		"BootMAC":           strings.ToLower(in.Seed.Machine.MAC),
		"ImageURL":          fmt.Sprintf("%s/boot/cloud-image/%s/disk.raw.zst", in.bootURL(), in.ImageVersion),
		"ImageSHA256":       in.ImageSHA256,
		"DiskBytes":         in.DiskBytes,
		"StageDir":          stageDir,
		"Target":            targetMount,
		"SeedDir":           seedDir,
		"ProdNetwork":       in.Seed.Machine.InstallNetwork.IsSet(),
		"NetworkConfigPath": networkCfgPath,
		"VerifyScriptPath":  verifyScriptPath,
		"Placed":            refs,
		"Enable":            enable,
	}
	if in.Seed.Profile.InstallDisk == "" {
		v["InstallDisk"] = "/dev/sda"
	}
	if in.SupportID != "" {
		v["SupportID"] = in.SupportID
		v["SupportURL"] = fmt.Sprintf("%s/boot/cloud-image/support/%s.tar", in.bootURL(), in.SupportID)
		v["SupportSHA256"] = in.SupportSHA256
	}
	if in.dataDiskEnabled() {
		v["DataDisk"] = in.Seed.Machine.DataDisk
		v["DataFS"] = dataFS(in.Seed.Profile)
		v["DataMount"] = dataMountPoint(in.Seed.Profile)
		v["DataLabel"] = dataLabel
		v["DataWipe"] = boolField(in.DataWipe)
	}
	return v
}

// dataFS is the profile's data filesystem, defaulting to ext4.
func dataFS(p *biz.Profile) string {
	if p.DataFS == "" {
		return string(biz.DataFSExt4)
	}
	return string(p.DataFS)
}

// boolField renders a template boolean as the "1"/"" the scripts test.
func boolField(b bool) string {
	if b {
		return "1"
	}
	return ""
}

// verifyVars are the verify.sh template values. The installed system checks
// its own hostname, firewall, network and production address; the root disk's
// stable identity is filled in by install.sh (__ROOT_DISK_ID__) once it knows
// the disk it wrote to.
func (in InstallInput) verifyVars() map[string]any {
	m := in.Seed.Machine
	v := map[string]any{
		"Hostname":    m.Name,
		"ProdAddress": m.InstallNetwork.Address,
		"ProdGateway": m.InstallNetwork.Gateway,
	}
	if in.dataDiskEnabled() {
		v["DataDisk"] = m.DataDisk
		v["DataMount"] = dataMountPoint(in.Seed.Profile)
		v["DataLabel"] = dataLabel
	}
	if pkgs := trimmedNonEmpty(in.Seed.Profile.Packages); len(pkgs) > 0 {
		v["Packages"] = pkgs
	}
	v["HasCommands"] = in.hasCommands()
	return v
}

// hasCommands reports whether the profile sets any first-boot command.
func (in InstallInput) hasCommands() bool {
	return len(trimmedNonEmpty(in.Seed.Profile.LateCommands)) > 0
}

func execScript(name string, data any) (string, error) {
	var b bytes.Buffer
	if err := scriptTpl.ExecuteTemplate(&b, name, data); err != nil {
		return "", fmt.Errorf("render %s: %w", name, err)
	}
	return b.String(), nil
}

// firstBootDeps replaces systemd's default dependencies for the first-boot
// units. Both run after cloud-init, and cloud-init.target and cloud-final.service
// are ordered after multi-user.target. With the default dependencies,
// multi-user.target is also ordered after every unit it wants, so the three form
// a cycle, and systemd breaks it at boot by silently dropping the netbootd unit.
// DefaultDependencies=no removes that implicit ordering; the lines below restore
// the rest of the defaults.
const firstBootDeps = `DefaultDependencies=no
Requires=sysinit.target
After=sysinit.target basic.target
Conflicts=shutdown.target
Before=shutdown.target
`

// verifyUnit runs verify.sh once on the installed system, after the network is
// up, unless a prior run already succeeded.
const verifyUnit = `[Unit]
Description=netbootd first-boot verification
` + firstBootDeps + `Wants=network-online.target
After=network-online.target sshd.service nftables.service systemd-networkd.service cloud-init.target
ConditionPathExists=!/var/lib/netbootd/verified
ConditionPathExists=/opt/netbootd/verify.sh

[Service]
Type=oneshot
RemainAfterExit=yes
EnvironmentFile=/etc/netbootd/verify.env
ExecStart=/opt/netbootd/verify.sh

[Install]
WantedBy=multi-user.target
`

// commandsUnit runs the first-boot commands once, after cloud-init has
// installed packages and before verification, so a failing command is caught.
const commandsUnit = `[Unit]
Description=netbootd first-boot commands
` + firstBootDeps + `Wants=network-online.target
After=network-online.target cloud-final.service
Before=netbootd-verify.service
ConditionPathExists=/opt/netbootd/commands.sh
ConditionPathExists=!/var/lib/netbootd/commands-result

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/opt/netbootd/commands.sh

[Install]
WantedBy=multi-user.target
`

const installUnit = `[Unit]
Description=netbootd Ubuntu cloud-image install
Wants=network-online.target
After=network-online.target

[Service]
Type=oneshot
ExecStart=/opt/netbootd/install.sh
StandardOutput=journal+console

[Install]
WantedBy=multi-user.target
`
