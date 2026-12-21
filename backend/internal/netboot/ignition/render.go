package ignition

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"text/template"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/netboot/shellkit"
)

const (
	installScriptPath = "/opt/netbootd/install.sh"
	targetPath        = "/opt/netbootd/target.ign"
	verifyScriptPath  = "/opt/netbootd/verify.sh"
	verifyDropinName  = "10-netbootd-verify-url.conf"
	// verifyEnvPath holds the verify token: root-only, unlike unit drop-ins.
	verifyEnvPath      = "/etc/netbootd/verify.env"
	defaultInstallDisk = "/dev/sda"
)

var (
	hostnameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	usernameRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	tokenRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
	// baseURLRe admits only characters that are inert in shell single quotes,
	// systemd Environment= lines (no %) and kernel command lines.
	baseURLRe = regexp.MustCompile(`^https?://(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.-]+)(:[0-9]{1,5})?(/[A-Za-z0-9._~/-]*)?$`)

	//go:embed scripts/*.tmpl
	scriptFS  embed.FS
	scriptTpl = template.Must(shellkit.Templates().ParseFS(scriptFS, "scripts/*.tmpl"))
)

// Input is everything needed to render a machine's Flatcar install config.
type Input struct {
	Machine        *biz.Machine
	Profile        *biz.Profile
	BootURL        string // boot HTTP base, e.g. http://10.0.0.1:8082
	VerifyURL      string // base reachable from production networks; default BootURL
	Token          string // install (seed) token
	VerifyToken    string // first-boot verification token (research R12)
	FlatcarVersion string
	Debug          bool // adds flatcar.autologin to the live kernel command line
	// 003-flatcar-lifecycle. The data disk and window override come from
	// Machine; these are the values the renderer cannot derive itself.
	DataWipe        bool   // this session wipes the data disk (token payload)
	UpdateServerURL string // configured internal update server; "" = none
	ComposeSHA256   string // pinned hash of Profile.ComposeVersion's sysext
	// ScriptToken is the installed host's long-lived script-runner token (005);
	// when set, the runner is staged and its timer enabled. ScriptInterval is
	// the poll interval (zero uses the runner default).
	ScriptToken    string
	ScriptInterval time.Duration
}

func (in Input) bootURL() string { return strings.TrimRight(in.BootURL, "/") }

func (in Input) verifyBase() string {
	if in.VerifyURL == "" {
		return in.bootURL()
	}
	return strings.TrimRight(in.VerifyURL, "/")
}

func (in Input) installDisk() string {
	if in.Profile.InstallDisk == "" {
		return defaultInstallDisk
	}
	return in.Profile.InstallDisk
}

// Cmdline is the live kernel command line (contracts §3.1).
func Cmdline(in Input) (string, error) {
	if err := in.validateBoot(); err != nil {
		return "", err
	}
	if in.Profile == nil {
		return "", errors.New("profile is required")
	}
	extra := in.Profile.KernelCmdlineExtra
	if strings.ContainsAny(extra, "\r\n\x00") {
		return "", errors.New("kernel_cmdline_extra must be a single line")
	}
	nic, err := bootNICArgs(in.Machine)
	if err != nil {
		return "", err
	}
	parts := append([]string{
		"flatcar.first_boot=1",
		"ignition.config.url=" + in.bootURL() + "/boot/ignition/" + in.Token,
	}, nic...)
	parts = append(parts, "console=tty0", "console=ttyS0")
	if in.Debug {
		parts = append(parts, "flatcar.autologin")
	}
	if extra = strings.TrimSpace(extra); extra != "" {
		parts = append(parts, extra)
	}
	return strings.Join(parts, " "), nil
}

// bootNICArgs pins the live system's network to the NIC the machine
// PXE-booted from (its registered MAC): with several NICs the initrd would
// otherwise DHCP on another one, where the boot server may be unreachable,
// and Ignition could never fetch its config. Nil machine (preview): none.
func bootNICArgs(m *biz.Machine) ([]string, error) {
	if m == nil {
		return nil, nil
	}
	hw, err := net.ParseMAC(m.MAC)
	if err != nil || len(hw) != 6 {
		return nil, fmt.Errorf("invalid machine MAC %q", m.MAC)
	}
	return []string{"ifname=boot:" + hw.String(), "ip=boot:dhcp"}, nil
}

func (in Input) validateBoot() error {
	if !baseURLRe.MatchString(in.BootURL) {
		return fmt.Errorf("invalid boot url %q", in.BootURL)
	}
	if !tokenRe.MatchString(in.Token) {
		return errors.New("invalid install token")
	}
	return nil
}

func (in Input) validate() error {
	if in.Machine == nil || in.Profile == nil {
		return errors.New("machine and profile are required")
	}
	if in.Profile.OSFamily != biz.OSFlatcar {
		return fmt.Errorf("profile os_family is %q, not flatcar", in.Profile.OSFamily)
	}
	if err := in.validateBoot(); err != nil {
		return err
	}
	if in.VerifyURL != "" && !baseURLRe.MatchString(in.VerifyURL) {
		return fmt.Errorf("invalid verify url %q", in.VerifyURL)
	}
	if !tokenRe.MatchString(in.VerifyToken) {
		return errors.New("invalid verify token")
	}
	if !biz.ValidFlatcarVersion(in.FlatcarVersion) {
		return fmt.Errorf("invalid flatcar version %q", in.FlatcarVersion)
	}
	if !hostnameRe.MatchString(in.Machine.Name) {
		return fmt.Errorf("machine name %q is not a valid hostname", in.Machine.Name)
	}
	if _, err := net.ParseMAC(in.Machine.MAC); err != nil {
		return fmt.Errorf("machine mac: %w", err)
	}
	return validateProfile(in.Profile)
}

func validateProfile(p *biz.Profile) error {
	if p.InstallDisk != "" && !biz.ValidInstallDisk(p.InstallDisk) {
		return fmt.Errorf("invalid install disk %q", p.InstallDisk)
	}
	if p.InstallUsername != "" && !usernameRe.MatchString(p.InstallUsername) {
		return fmt.Errorf("invalid install username %q", p.InstallUsername)
	}
	if len(p.SSHAuthorizedKeys) == 0 {
		return errors.New("flatcar profiles need at least one ssh key")
	}
	for _, k := range append([]string{p.InstallPasswordHash}, p.SSHAuthorizedKeys...) {
		if strings.ContainsAny(k, "\r\n\x00") {
			return errors.New("ssh keys and the password hash must be single lines")
		}
	}
	return biz.ParseFirewallAllow(p.FirewallAllow)
}

// RenderInstall renders the stage-1 install config: the target config is
// rendered and translated first, then embedded in the install config, which
// is translated again (contracts §3.3). On any error the result is "".
func RenderInstall(in Input) (string, error) {
	if err := in.validate(); err != nil {
		return "", fmt.Errorf("render flatcar install: %w", err)
	}
	target, err := renderTarget(in)
	if err != nil {
		return "", fmt.Errorf("render flatcar target: %w", err)
	}
	script, err := execScript("install.sh.tmpl", installVars(in))
	if err != nil {
		return "", err
	}
	out, err := translate(butaneDoc{
		Storage: &storage{Files: []file{
			newFile(installScriptPath, 0o700, script), newFile(targetPath, 0o600, target),
		}},
		Systemd: &systemd{Units: []unit{{Name: "netbootd-install.service", Enabled: ptr(true), Contents: installUnit}}},
	})
	if err != nil {
		return "", fmt.Errorf("render flatcar install: %w", err)
	}
	return out, nil
}

// renderTarget renders the installed system's config: users, hostname,
// network, hardening (R11) and first-boot verification (R12).
func renderTarget(in Input) (string, error) {
	netFiles, err := networkFiles(in.Machine, in.Profile.DefaultDNS)
	if err != nil {
		return "", err
	}
	hardFiles, hardUnits, err := hardening(in.Profile.FirewallAllow)
	if err != nil {
		return "", err
	}
	verify, err := execScript("verify.sh.tmpl", verifyVars(in))
	if err != nil {
		return "", err
	}
	files := append([]file{newFile("/etc/hostname", 0o644, in.Machine.Name+"\n")}, netFiles...)
	files = append(append(files, hardFiles...), newFile(verifyScriptPath, 0o700, verify),
		newFile(verifyEnvPath, 0o600, "NETBOOTD_VERIFY_URL="+in.verifyBase()+"/boot/verify/"+in.VerifyToken+"\n"))
	verifyUnitDef := unit{
		Name: "netbootd-verify.service", Enabled: ptr(true), Contents: verifyUnit,
		Dropins: []dropin{{Name: verifyDropinName, Contents: "[Service]\nEnvironmentFile=" + verifyEnvPath + "\n"}},
	}
	life, err := renderLifecycle(in)
	if err != nil {
		return "", err
	}
	storageFiles := append(files, life.files...)
	units := append(append(hardUnits, verifyUnitDef), life.units...)
	// Script repository runner (005): stage it so the installed host polls for,
	// verifies and runs its assigned scripts.
	if in.ScriptToken != "" {
		scriptFiles, scriptUnits, err := scriptStaging(in)
		if err != nil {
			return "", err
		}
		storageFiles = append(storageFiles, scriptFiles...)
		units = append(units, scriptUnits...)
	}
	doc := butaneDoc{
		Passwd: &passwd{Users: []user{targetUser(in.Profile)}},
		Storage: &storage{Files: storageFiles, Links: life.links,
			Disks: life.disks, Filesystems: life.filesystems},
		Systemd: &systemd{Units: units},
	}
	// The operator snippet is re-validated at render time and merged as an
	// explicit data URL (research R10).
	extra, err := translateExtra(in.Profile.ButaneExtra, targetUser(in.Profile).Name)
	if err != nil {
		return "", err
	}
	if extra != "" {
		doc.Ignition = &ignitionSec{}
		doc.Ignition.Config.Merge = []source{{Source: dataURL(extra)}}
	}
	return translate(doc)
}

// targetUser is the built-in core user, or the named admin user (R6).
func targetUser(p *biz.Profile) user {
	u := user{Name: "core", SSHAuthorizedKeys: p.SSHAuthorizedKeys}
	if p.InstallUsername != "" && p.InstallUsername != "core" {
		u.Name, u.Groups = p.InstallUsername, []string{"sudo", "docker"}
	}
	if p.InstallPasswordHash != "" {
		u.PasswordHash = ptr(p.InstallPasswordHash)
	}
	return u
}

func execScript(name string, data map[string]any) (string, error) {
	var b bytes.Buffer
	if err := scriptTpl.ExecuteTemplate(&b, name, data); err != nil {
		return "", fmt.Errorf("render %s: %w", name, err)
	}
	return b.String(), nil
}

const installUnit = `[Unit]
Description=netbootd Flatcar install
Wants=network-online.target
After=network-online.target

[Service]
Type=oneshot
ExecStart=/opt/netbootd/install.sh
StandardOutput=journal+console

[Install]
WantedBy=multi-user.target
`

const verifyUnit = `[Unit]
Description=netbootd first-boot verification
Wants=network-online.target
After=network-online.target sshd.socket nftables.service systemd-networkd.service locksmithd.service docker.service
ConditionPathExists=!/var/lib/netbootd/verified
ConditionPathExists=/opt/netbootd/verify.sh

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/opt/netbootd/verify.sh

[Install]
WantedBy=multi-user.target
`
