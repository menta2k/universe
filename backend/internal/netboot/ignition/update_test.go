package ignition

import (
	"strings"
	"testing"
)

const testUpdateURL = "http://nebraska.lan:8000/v1/update/"

func updateConf(t *testing.T, in Input) (string, int) {
	t.Helper()
	_, _, target := renderBoth(t, in)
	return target.file(t, updateConfPath)
}

func TestRenderUpdateConf(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Input)
		want string
	}{
		{"internal with window", func(in *Input) {
			in.UpdateServerURL = testUpdateURL
			in.Profile.WindowStart, in.Profile.WindowLength = "Thu 04:00", "2h"
		}, "GROUP=stable\nSERVER=" + testUpdateURL + "\nREBOOT_STRATEGY=reboot\n" +
			"LOCKSMITHD_REBOOT_WINDOW_START=\"Thu 04:00\"\nLOCKSMITHD_REBOOT_WINDOW_LENGTH=2h\n"},
		{"default without server is disabled", func(*Input) {},
			"GROUP=stable\nSERVER=disabled\nREBOOT_STRATEGY=reboot\n"},
		{"explicit disabled", func(in *Input) {
			in.UpdateServerURL, in.Profile.UpdateSource = testUpdateURL, "disabled"
		}, "GROUP=stable\nSERVER=disabled\nREBOOT_STRATEGY=reboot\n"},
		{"public omits SERVER", func(in *Input) { in.Profile.UpdateSource = "public" },
			"GROUP=stable\nREBOOT_STRATEGY=reboot\n"},
		{"strategy off", func(in *Input) {
			in.UpdateServerURL, in.Profile.RebootStrategy = testUpdateURL, "off"
		}, "GROUP=stable\nSERVER=" + testUpdateURL + "\nREBOOT_STRATEGY=off\n"},
		{"machine override changes START only", func(in *Input) {
			in.Profile.WindowStart, in.Profile.WindowLength = "Thu 04:00", "2h"
			in.Machine.WindowStartOverride = "Fri 01:30"
		}, "GROUP=stable\nSERVER=disabled\nREBOOT_STRATEGY=reboot\n" +
			"LOCKSMITHD_REBOOT_WINDOW_START=\"Fri 01:30\"\nLOCKSMITHD_REBOOT_WINDOW_LENGTH=2h\n"},
		{"group override", func(in *Input) { in.Profile.UpdateGroup = "canary" },
			"GROUP=canary\nSERVER=disabled\nREBOOT_STRATEGY=reboot\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := baseInput()
			c.mut(&in)
			got, mode := updateConf(t, in)
			if got != c.want || mode != 0o644 {
				t.Errorf("update.conf (mode %o) =\n%s\nwant\n%s", mode, got, c.want)
			}
		})
	}
}

func TestRenderUpdateConfGolden(t *testing.T) {
	in := baseInput()
	in.UpdateServerURL = testUpdateURL
	in.Profile.WindowStart, in.Profile.WindowLength = "Thu 04:00", "2h"
	out, err := RenderInstall(in)
	if err != nil {
		t.Fatal(err)
	}
	goldenCheck(t, "update_internal_window", out)
}

// No value reaching update.conf can inject a second line.
func TestRenderUpdateConfRejectsInjection(t *testing.T) {
	cases := map[string]func(*Input){
		"group newline":  func(in *Input) { in.Profile.UpdateGroup = "stable\nSERVER=http://evil/" },
		"url newline":    func(in *Input) { in.UpdateServerURL = "http://x/v1/update/\nGROUP=evil" },
		"window newline": func(in *Input) { in.Profile.WindowStart, in.Profile.WindowLength = "04:00\nX=1", "1h" },
		"length bad":     func(in *Input) { in.Profile.WindowStart, in.Profile.WindowLength = "04:00", "1h\nX=1" },
		"override bad": func(in *Input) {
			in.Profile.WindowStart, in.Profile.WindowLength, in.Machine.WindowStartOverride = "04:00", "1h", "x\n"
		},
		"internal no url": func(in *Input) { in.Profile.UpdateSource = "internal" },
		"bad source":      func(in *Input) { in.Profile.UpdateSource = "nebraska" },
		"bad strategy":    func(in *Input) { in.Profile.RebootStrategy = "etcd-lock" },
	}
	for name, mut := range cases {
		in := baseInput()
		mut(&in)
		if out, err := RenderInstall(in); err == nil || strings.Contains(out, "evil") {
			t.Errorf("%s: rendered", name)
		}
	}
}
