package shellkit

import (
	"os/exec"
	"testing"
)

func TestQuoteSurvivesTheShell(t *testing.T) {
	for _, s := range []string{"", "plain", "it's", `a"b`, "$(id) `id` $HOME", "line\nbreak", `back\slash`, "'; rm -rf / #"} {
		out, err := exec.Command("sh", "-c", "printf %s "+Quote(s)).Output() // #nosec G204 -- the quoting is what is tested
		if err != nil || string(out) != s {
			t.Errorf("Quote(%q): shell saw %q, err %v", s, out, err)
		}
	}
}

func TestTemplatesAreIndependent(t *testing.T) {
	a := Templates()
	for _, name := range []string{"diskid.sh.tmpl", "preflight.sh.tmpl"} {
		if a.Lookup(name) == nil {
			t.Errorf("missing %s", name)
		}
	}
	if _, err := a.New("own.tmpl").Parse("x"); err != nil {
		t.Fatal(err)
	}
	if Templates().Lookup("own.tmpl") != nil {
		t.Error("callers share one template set")
	}
}
