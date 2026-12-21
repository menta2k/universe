package ignition

import (
	"fmt"

	"github.com/menta2k/universe/backend/internal/netboot/scriptrun"
)

// scriptStaging renders the script-repository runner (005) into Butane form for
// the installed Flatcar system: the runner script and its env file become
// storage files, and the service + timer become systemd units with the timer
// enabled (so Ignition creates the enable symlink). The runner reaches the boot
// server at the production-reachable base, like first-boot verification.
func scriptStaging(in Input) ([]file, []unit, error) {
	rendered, err := scriptrun.Render(scriptrun.Input{
		BootURL: in.verifyBase(), Token: in.ScriptToken, Interval: in.ScriptInterval,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("stage script runner: %w", err)
	}
	var files []file
	var units []unit
	for _, f := range rendered {
		switch f.Path {
		case scriptrun.ServicePath:
			units = append(units, unit{Name: scriptrun.ServiceName, Contents: f.Content})
		case scriptrun.TimerPath:
			units = append(units, unit{Name: scriptrun.TimerName, Enabled: ptr(true), Contents: f.Content})
		default:
			files = append(files, newFile(f.Path, f.Mode, f.Content))
		}
	}
	return files, units, nil
}
