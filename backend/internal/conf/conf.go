// Package conf loads and validates the netbootd configuration file.
// Validation is fail-fast: the process must not start with an incomplete
// or insecure configuration (Constitution: Secure by Default).
package conf

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	DefaultStaleSessionTimeout   = 60 * time.Minute
	DefaultEventRetentionDays    = 90
	DefaultSeedTokenTTL          = 30 * time.Minute
	DefaultLeaseTTL              = time.Hour
	DefaultVerifyTimeout         = 30 * time.Minute
	DefaultFlatcarInstallTimeout = 90 * time.Minute
	minBootstrapPasswordLen      = 12
)

// Duration wraps time.Duration for YAML string parsing ("60m").
type Duration string

// Duration parses the value; Load has already validated it.
func (d Duration) Duration() time.Duration {
	v, _ := time.ParseDuration(string(d))
	return v
}

type Server struct {
	HTTPAddr string `yaml:"http_addr"`
	GRPCAddr string `yaml:"grpc_addr"`
	// BootHTTPAddr is the machine-facing boot service listen address.
	BootHTTPAddr string `yaml:"boot_http_addr"`
	// BootHTTPInterface restricts the boot service to one network interface:
	// its IPv4 address replaces the host part of BootHTTPAddr. Empty = all.
	BootHTTPInterface string `yaml:"boot_http_interface"`
	// ExternalBootURL is the URL booting machines use to reach the boot
	// service (embedded in DHCP options and iPXE scripts).
	ExternalBootURL string `yaml:"external_boot_url"`
}

type Database struct {
	DSN string `yaml:"dsn"`
}

type Valkey struct {
	// Addr is a single Valkey endpoint (standalone or one cluster seed).
	Addr string `yaml:"addr"`
	// Addrs lists multiple seed endpoints for a Valkey Cluster. When set it
	// takes precedence over Addr. The client auto-detects cluster mode from
	// any reachable seed, so listing several tolerates a seed being down at
	// startup. Standalone deployments can keep using Addr.
	Addrs    []string `yaml:"addrs"`
	Username string   `yaml:"username"`
	Password string   `yaml:"password"`
}

// Endpoints returns the seed addresses to dial: Addrs (trimmed, blanks
// dropped) when non-empty, otherwise the single Addr.
func (v Valkey) Endpoints() []string {
	var out []string
	for _, a := range v.Addrs {
		if t := strings.TrimSpace(a); t != "" {
			out = append(out, t)
		}
	}
	if len(out) > 0 {
		return out
	}
	if t := strings.TrimSpace(v.Addr); t != "" {
		return []string{t}
	}
	return nil
}

type Artifacts struct {
	Root           string `yaml:"root"`
	MaxUploadBytes int64  `yaml:"max_upload_bytes"`
}

type Netboot struct {
	DHCPInterface string `yaml:"dhcp_interface"`
	DHCPAddr      string `yaml:"dhcp_addr"`
	TFTPAddr      string `yaml:"tftp_addr"`
	// TFTPInterface restricts TFTP to one network interface: its IPv4
	// address replaces the host part of TFTPAddr. Empty = all interfaces.
	TFTPInterface       string   `yaml:"tftp_interface"`
	StaleSessionTimeout Duration `yaml:"stale_session_timeout"`
	SeedTokenTTL        Duration `yaml:"seed_token_ttl"`
	LeaseTTL            Duration `yaml:"lease_ttl"`
}

type Events struct {
	RetentionDays int `yaml:"retention_days"`
}

// BootFiles configures startup auto-fetch of kernel/initrd boot artifacts.
type BootFiles struct {
	// AutoFetch enables fetching missing kernel/initrd at startup.
	AutoFetch bool `yaml:"auto_fetch"`
	// ServeISO makes the daemon also fetch + serve the full install ISO and
	// point casper at it (url=) so the installer's root filesystem loads over
	// HTTP. Needed for Ubuntu live-server installs on networks without media.
	// url=<iso> loads the whole ISO into RAM (needs ~12 GB+); prefer NFSRoot
	// for memory-constrained targets.
	ServeISO bool `yaml:"serve_iso"`
	// NFSRoot fetches the ISO, loop-mounts it, and exports the tree over NFS so
	// casper mounts the squashfs live (paged, low memory: ~4 GB targets work)
	// via netboot=nfs instead of url=<iso>. Requires the daemon to run as root
	// (CAP_SYS_ADMIN) to loop-mount. Takes precedence over ServeISO.
	NFSRoot bool `yaml:"nfs_root"`
	// NFSAddr is the NFSv3 listen address (default ":2049").
	NFSAddr string `yaml:"nfs_addr"`
	// Releases to ensure (defaults to noble + jammy when empty).
	Releases []string `yaml:"releases"`
	// ISOURLs optionally overrides the ISO location per release codename
	// (for mirrors / air-gapped networks). Empty = discover from Ubuntu.
	ISOURLs map[string]string `yaml:"iso_urls"`
	// Flatcar configures Flatcar Container Linux boot files (002-flatcar).
	Flatcar FlatcarFiles `yaml:"flatcar"`
	// Compose configures mirrored docker-compose sysext images (003).
	Compose ComposeFiles `yaml:"compose"`
	// CloudImage configures the Ubuntu minimal cloud image (004).
	CloudImage CloudImageFiles `yaml:"cloud_image"`
	// ScriptRepo configures the bash script repository (005).
	ScriptRepo ScriptRepoFiles `yaml:"script_repo"`
}

// ScriptRepoFiles configures the script repository (005). Off by default
// (Secure by Default): no host-facing script routes and no runner staging
// until an operator enables it.
type ScriptRepoFiles struct {
	// Enabled turns on the host-facing script-delivery routes and stages the
	// runner on provisioned hosts.
	Enabled bool `yaml:"enabled"`
	// MaxScriptBytes bounds a stored script version (default 1 MiB).
	MaxScriptBytes int64 `yaml:"max_script_bytes"`
	// ExecutionTimeout bounds how long a pending run may go unreported before
	// the sweeper marks it timed_out (default 30m).
	ExecutionTimeout Duration `yaml:"execution_timeout"`
	// TokenTTL is the lifetime of a provisioned host's long-lived script token;
	// the host-channel refreshes it on each check-in, so a host that polls
	// within the window keeps its token (default 720h = 30 days).
	TokenTTL Duration `yaml:"token_ttl"`
	// RunInterval is how often the staged runner polls for pending scripts
	// (default 10m).
	RunInterval Duration `yaml:"run_interval"`
}

// CloudImageFiles configures mirroring the Ubuntu minimal cloud image, the
// packages added to it, and the live system that installs it.
type CloudImageFiles struct {
	// Enabled fetches all three at startup.
	Enabled bool `yaml:"enabled"`
	// BaseURL holds <release>/release-<version>/; https only, because the
	// signed files do not name the version.
	// Default: https://cloud-images.ubuntu.com/minimal/releases
	BaseURL string `yaml:"base_url"`
	// ArchiveURL is the Ubuntu package archive. Plain http is allowed: the
	// signature chain protects the content.
	// Default: https://archive.ubuntu.com/ubuntu
	ArchiveURL string `yaml:"archive_url"`
	// SigningKeyFile and ArchiveKeyFile override the embedded keys.
	SigningKeyFile string `yaml:"signing_key_file"`
	ArchiveKeyFile string `yaml:"archive_key_file"`
}

// ComposeFiles configures the docker-compose system-extension mirror (003).
type ComposeFiles struct {
	// AutoFetch ensures Versions at startup (best effort).
	AutoFetch bool `yaml:"auto_fetch"`
	// Versions of Compose to mirror, e.g. ["5.8.1"].
	Versions []string `yaml:"versions"`
	// BaseURL serves SHA256SUMS and docker-compose-<v>-x86-64.raw; https only.
	// Default: https://extensions.flatcar.org/extensions/docker-compose/
	BaseURL string `yaml:"base_url"`
}

// FlatcarFiles configures fetching and verifying Flatcar boot files.
type FlatcarFiles struct {
	// AutoFetch ensures the configured channels/pins at startup.
	AutoFetch bool `yaml:"auto_fetch"`
	// Channels to keep at their current version (stable|beta|alpha).
	Channels []string `yaml:"channels"`
	// Pinned extra versions; the channel selects the download host.
	Pinned []FlatcarPin `yaml:"pinned"`
	// BaseURL overrides https://{channel}.release.flatcar-linux.net/amd64-usr
	// ("{channel}" is substituted) for internal mirrors.
	BaseURL string `yaml:"base_url"`
	// SigningKeyFile overrides the embedded Flatcar image signing key.
	SigningKeyFile string `yaml:"signing_key_file"`
	// UpdateServerURL is the internal (Nebraska) Omaha endpoint installed
	// hosts use, e.g. http://nebraska.lan:8000/v1/update/ (003). Empty means
	// the internal update source is unavailable.
	UpdateServerURL string `yaml:"update_server_url"`
	// PackageDir is Nebraska's flatcar-packages-path; verified update
	// payloads are published there. Empty: stored but not published.
	PackageDir string `yaml:"package_dir"`
	// FetchUpdatePayloads also mirrors each release's update payload
	// (default true).
	FetchUpdatePayloads *bool `yaml:"fetch_update_payloads"`
}

// UpdatePayloadsEnabled reports whether update payloads are mirrored.
func (f FlatcarFiles) UpdatePayloadsEnabled() bool {
	return f.FetchUpdatePayloads == nil || *f.FetchUpdatePayloads
}

// FlatcarPin is one pinned Flatcar version.
type FlatcarPin struct {
	Channel string `yaml:"channel"`
	Version string `yaml:"version"`
}

// Boot configures machine-facing install behaviour shared by OS families.
type Boot struct {
	// Debug adds flatcar.autologin to Flatcar kernel command lines.
	Debug bool `yaml:"debug"`
	// VerifyURL is the base URL installed hosts use for /boot/verify; empty
	// means server.external_boot_url.
	VerifyURL string `yaml:"verify_url"`
	// VerifyTimeout fails sessions stuck in verifying (default 30m).
	VerifyTimeout Duration `yaml:"verify_timeout"`
	// FlatcarInstallTimeout bounds a Flatcar install from its Ignition fetch
	// (default 90m); also the extended install-token TTL.
	FlatcarInstallTimeout Duration `yaml:"flatcar_install_timeout"`
}

type BootstrapOperator struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

type Config struct {
	Server            Server            `yaml:"server"`
	Database          Database          `yaml:"database"`
	Valkey            Valkey            `yaml:"valkey"`
	Artifacts         Artifacts         `yaml:"artifacts"`
	Netboot           Netboot           `yaml:"netboot"`
	Events            Events            `yaml:"events"`
	BootFiles         BootFiles         `yaml:"boot_files"`
	Boot              Boot              `yaml:"boot"`
	BootstrapOperator BootstrapOperator `yaml:"bootstrap_operator"`
}

// Load reads, defaults, and validates the configuration at path.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- path is operator-supplied by design
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c Config
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	applyDefaults(&c)
	if err := validate(&c); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return &c, nil
}

func applyDefaults(c *Config) {
	if c.Server.HTTPAddr == "" {
		c.Server.HTTPAddr = ":8080"
	}
	if c.Server.GRPCAddr == "" {
		c.Server.GRPCAddr = ":9090"
	}
	if c.Server.BootHTTPAddr == "" {
		c.Server.BootHTTPAddr = ":8082"
	}
	if c.Netboot.DHCPAddr == "" {
		c.Netboot.DHCPAddr = ":67"
	}
	if c.Netboot.TFTPAddr == "" {
		c.Netboot.TFTPAddr = ":69"
	}
	if c.Netboot.StaleSessionTimeout == "" {
		c.Netboot.StaleSessionTimeout = Duration(DefaultStaleSessionTimeout.String())
	}
	if c.Netboot.SeedTokenTTL == "" {
		c.Netboot.SeedTokenTTL = Duration(DefaultSeedTokenTTL.String())
	}
	if c.Boot.VerifyTimeout == "" {
		c.Boot.VerifyTimeout = Duration(DefaultVerifyTimeout.String())
	}
	if c.Boot.FlatcarInstallTimeout == "" {
		c.Boot.FlatcarInstallTimeout = Duration(DefaultFlatcarInstallTimeout.String())
	}
	if c.Netboot.LeaseTTL == "" {
		c.Netboot.LeaseTTL = Duration(DefaultLeaseTTL.String())
	}
	if c.Events.RetentionDays == 0 {
		c.Events.RetentionDays = DefaultEventRetentionDays
	}
	if c.Artifacts.MaxUploadBytes == 0 {
		c.Artifacts.MaxUploadBytes = 4 << 30 // 4 GiB
	}
	if c.BootFiles.ScriptRepo.MaxScriptBytes == 0 {
		c.BootFiles.ScriptRepo.MaxScriptBytes = 1 << 20 // 1 MiB
	}
	if c.BootFiles.ScriptRepo.ExecutionTimeout == "" {
		c.BootFiles.ScriptRepo.ExecutionTimeout = Duration("30m")
	}
	if c.BootFiles.ScriptRepo.TokenTTL == "" {
		c.BootFiles.ScriptRepo.TokenTTL = Duration("720h")
	}
	if c.BootFiles.ScriptRepo.RunInterval == "" {
		c.BootFiles.ScriptRepo.RunInterval = Duration("10m")
	}
}

func validate(c *Config) error {
	var errs []error
	req := func(field, value string) {
		if value == "" {
			errs = append(errs, fmt.Errorf("%s is required", field))
		}
	}
	req("database.dsn", c.Database.DSN)
	if len(c.Valkey.Endpoints()) == 0 {
		errs = append(errs, fmt.Errorf("valkey.addr or valkey.addrs is required"))
	}
	req("artifacts.root", c.Artifacts.Root)
	req("server.external_boot_url", c.Server.ExternalBootURL)
	req("netboot.dhcp_interface", c.Netboot.DHCPInterface)
	req("bootstrap_operator.username", c.BootstrapOperator.Username)

	for field, d := range map[string]Duration{
		"netboot.stale_session_timeout": c.Netboot.StaleSessionTimeout,
		"netboot.seed_token_ttl":        c.Netboot.SeedTokenTTL,
		"netboot.lease_ttl":             c.Netboot.LeaseTTL,
	} {
		if _, err := time.ParseDuration(string(d)); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", field, err))
		}
	}
	errs = append(errs, validateBoot(c.Boot)...)
	errs = append(errs, validateFlatcar(c.BootFiles.Flatcar)...)
	errs = append(errs, validateLifecycle(c.BootFiles)...)
	errs = append(errs, validateCloudImage(c.BootFiles.CloudImage)...)
	errs = append(errs, validateScriptRepo(c.BootFiles.ScriptRepo)...)
	if len(c.BootstrapOperator.Password) < minBootstrapPasswordLen {
		errs = append(errs, fmt.Errorf(
			"bootstrap_operator.password must be at least %d characters", minBootstrapPasswordLen))
	}
	return errors.Join(errs...)
}

var flatcarVersionRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

func validFlatcarChannel(c string) bool { return c == "stable" || c == "beta" || c == "alpha" }

func validateBoot(b Boot) []error {
	var errs []error
	for field, d := range map[string]Duration{
		"boot.verify_timeout":          b.VerifyTimeout,
		"boot.flatcar_install_timeout": b.FlatcarInstallTimeout,
	} {
		v, err := time.ParseDuration(string(d))
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", field, err))
		case v <= 0:
			errs = append(errs, fmt.Errorf("%s must be positive", field))
		}
	}
	return errs
}

func validateFlatcar(f FlatcarFiles) []error {
	var errs []error
	for _, ch := range f.Channels {
		if !validFlatcarChannel(ch) {
			errs = append(errs, fmt.Errorf("boot_files.flatcar.channels: unknown channel %q", ch))
		}
	}
	for i, p := range f.Pinned {
		if !validFlatcarChannel(p.Channel) {
			errs = append(errs, fmt.Errorf("boot_files.flatcar.pinned[%d]: unknown channel %q", i, p.Channel))
		}
		if !flatcarVersionRe.MatchString(p.Version) {
			errs = append(errs, fmt.Errorf("boot_files.flatcar.pinned[%d]: version must look like 4757.2.5", i))
		}
	}
	return errs
}

// validateLifecycle checks the 003 update-server, package-dir and Compose
// mirror settings.
func validateLifecycle(b BootFiles) []error {
	var errs []error
	if u := b.Flatcar.UpdateServerURL; u != "" {
		p, err := url.Parse(u)
		if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" ||
			!strings.HasSuffix(p.Path, "/v1/update/") {
			errs = append(errs, fmt.Errorf("boot_files.flatcar.update_server_url must be an http(s) URL ending in /v1/update/"))
		}
	}
	if d := b.Flatcar.PackageDir; d != "" && !filepath.IsAbs(d) {
		errs = append(errs, fmt.Errorf("boot_files.flatcar.package_dir must be an absolute path"))
	}
	for i, v := range b.Compose.Versions {
		if !flatcarVersionRe.MatchString(v) {
			errs = append(errs, fmt.Errorf("boot_files.compose.versions[%d]: version must look like 5.8.1", i))
		}
	}
	if u := b.Compose.BaseURL; u != "" {
		if p, err := url.Parse(u); err != nil || p.Scheme != "https" || p.Host == "" {
			errs = append(errs, fmt.Errorf("boot_files.compose.base_url must be an https URL"))
		}
	}
	return errs
}

// validateScriptRepo checks the 005 script-repository bounds, when set.
func validateScriptRepo(s ScriptRepoFiles) []error {
	var errs []error
	if s.MaxScriptBytes < 0 {
		errs = append(errs, errors.New("boot_files.script_repo.max_script_bytes must not be negative"))
	}
	for _, d := range []struct {
		name string
		val  Duration
	}{
		{"execution_timeout", s.ExecutionTimeout},
		{"token_ttl", s.TokenTTL},
		{"run_interval", s.RunInterval},
	} {
		if d.val == "" {
			continue
		}
		if v, err := time.ParseDuration(string(d.val)); err != nil {
			errs = append(errs, fmt.Errorf("boot_files.script_repo.%s: %w", d.name, err))
		} else if v <= 0 {
			errs = append(errs, fmt.Errorf("boot_files.script_repo.%s must be positive", d.name))
		}
	}
	return errs
}

// validateCloudImage checks the 004 mirror URLs and key overrides.
func validateCloudImage(c CloudImageFiles) []error {
	var errs []error
	if c.BaseURL != "" {
		if p, err := url.Parse(c.BaseURL); err != nil || p.Scheme != "https" || p.Host == "" {
			errs = append(errs, errors.New("boot_files.cloud_image.base_url must be an https URL"))
		}
	}
	if c.ArchiveURL != "" {
		p, err := url.Parse(c.ArchiveURL)
		if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
			errs = append(errs, errors.New("boot_files.cloud_image.archive_url must be an http(s) URL"))
		}
	}
	for field, f := range map[string]string{"signing_key_file": c.SigningKeyFile, "archive_key_file": c.ArchiveKeyFile} {
		if f != "" && !filepath.IsAbs(f) {
			errs = append(errs, fmt.Errorf("boot_files.cloud_image.%s must be an absolute path", field))
		}
	}
	return errs
}
