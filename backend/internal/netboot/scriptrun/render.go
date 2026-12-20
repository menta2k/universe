package scriptrun

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"text/template"
	"time"

	"github.com/menta2k/universe/backend/internal/netboot/shellkit"
)

//go:embed scripts/*.tmpl
var scriptFS embed.FS

var tpl = template.Must(shellkit.Templates().ParseFS(scriptFS, "scripts/*.tmpl"))

// Target paths on the installed host (host-channel contract §5).
const (
	RunnerPath  = "/opt/netbootd/script-runner.sh"
	EnvPath     = "/etc/netbootd/script-runner.env"
	ServicePath = "/etc/systemd/system/netbootd-scripts.service"
	TimerPath   = "/etc/systemd/system/netbootd-scripts.timer"
	// DoneDir holds a per-(assignment,version) marker so a finished item is
	// never re-run after a crash mid-cycle.
	DoneDir = "/var/lib/netbootd/scripts"
	// ServiceName / TimerName are enabled on the installed system.
	ServiceName = "netbootd-scripts.service"
	TimerName   = "netbootd-scripts.timer"
)

const defaultInterval = 10 * time.Minute

var (
	tokenRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
	baseURLRe = regexp.MustCompile(`^https?://(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.-]+)(:[0-9]{1,5})?(/[A-Za-z0-9._~/-]*)?$`)
)

// File is one file the runner staging installs on the host, with its final
// path and mode.
type File struct {
	Path    string
	Mode    int
	Content string
}

// Input is everything the runner needs: where to reach the boot server and the
// long-lived per-host script token that authorizes it.
type Input struct {
	BootURL  string
	Token    string
	Interval time.Duration
}

func (in Input) bootURL() string { return strings.TrimRight(in.BootURL, "/") }

func (in Input) validate() error {
	if !baseURLRe.MatchString(in.BootURL) {
		return fmt.Errorf("invalid boot url %q", in.BootURL)
	}
	if !tokenRe.MatchString(in.Token) {
		return errors.New("invalid script token")
	}
	return nil
}

// tmplData is the view the templates render against.
type tmplData struct {
	BootURL     string
	Token       string
	RunnerPath  string
	EnvPath     string
	DoneDir     string
	IntervalSec int
	OutputMax   int
}

// Render produces the runner script, its env file, and the systemd service +
// timer to stage on the installed host. On any error the result is nil.
func Render(in Input) ([]File, error) {
	if err := in.validate(); err != nil {
		return nil, fmt.Errorf("render script runner: %w", err)
	}
	interval := in.Interval
	if interval <= 0 {
		interval = defaultInterval
	}
	data := tmplData{
		BootURL:     in.bootURL(),
		Token:       in.Token,
		RunnerPath:  RunnerPath,
		EnvPath:     EnvPath,
		DoneDir:     DoneDir,
		IntervalSec: int(interval.Seconds()),
		OutputMax:   16 << 10,
	}
	runner, err := renderTmpl("runner.sh.tmpl", data)
	if err != nil {
		return nil, err
	}
	env, err := renderTmpl("script-runner.env.tmpl", data)
	if err != nil {
		return nil, err
	}
	service, err := renderTmpl("netbootd-scripts.service.tmpl", data)
	if err != nil {
		return nil, err
	}
	timer, err := renderTmpl("netbootd-scripts.timer.tmpl", data)
	if err != nil {
		return nil, err
	}
	return []File{
		{Path: RunnerPath, Mode: 0o755, Content: runner},
		{Path: EnvPath, Mode: 0o600, Content: env}, // holds the host token
		{Path: ServicePath, Mode: 0o644, Content: service},
		{Path: TimerPath, Mode: 0o644, Content: timer},
	}, nil
}

func renderTmpl(name string, data tmplData) (string, error) {
	var b bytes.Buffer
	if err := tpl.ExecuteTemplate(&b, name, data); err != nil {
		return "", fmt.Errorf("render %s: %w", name, err)
	}
	return b.String(), nil
}
