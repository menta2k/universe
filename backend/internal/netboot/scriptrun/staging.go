package scriptrun

import (
	"fmt"
	"strings"
)

// Staging is the first-boot material that installs the script runner on a host:
// the files to drop and the shell commands to enable the timer. Each OS
// family's provision renderer maps this onto its own mechanism (cloud-init
// write_files/runcmd, an Ignition unit, an autoinstall late-command, …) so the
// runner starts polling after install.
type Staging struct {
	Files  []File
	Runcmd []string
}

// enableCmds enables and starts the runner timer once its unit files are on
// disk; the daemon-reload picks up the freshly written unit.
func enableCmds() []string {
	return []string{
		"systemctl daemon-reload",
		fmt.Sprintf("systemctl enable --now %s", TimerName),
	}
}

// RenderStaging renders the runner and returns the files plus the enable
// commands, so a provision path can inject both. It reuses Render's validation.
func RenderStaging(in Input) (*Staging, error) {
	files, err := Render(in)
	if err != nil {
		return nil, err
	}
	return &Staging{Files: files, Runcmd: enableCmds()}, nil
}

// CloudInitWriteFiles renders the staging files as cloud-init #cloud-config
// write_files entries (indented under a `write_files:` key). It does not emit
// the key itself so callers can merge it with other write_files. Content is
// emitted with a block scalar to preserve the scripts verbatim.
func (s *Staging) CloudInitWriteFiles(indent string) string {
	var b strings.Builder
	for _, f := range s.Files {
		fmt.Fprintf(&b, "%s- path: %s\n", indent, f.Path)
		fmt.Fprintf(&b, "%s  permissions: \"%#o\"\n", indent, f.Mode)
		fmt.Fprintf(&b, "%s  content: |\n", indent)
		for _, line := range strings.Split(f.Content, "\n") {
			// A block scalar keeps blank lines; indent every line four deeper.
			if line == "" {
				b.WriteString("\n")
				continue
			}
			fmt.Fprintf(&b, "%s    %s\n", indent, line)
		}
	}
	return b.String()
}
