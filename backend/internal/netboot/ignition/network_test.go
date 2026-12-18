package ignition

import (
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
)

func prodMachine() *biz.Machine {
	return &biz.Machine{
		Name: "node1", MAC: "52:54:00:AA:BB:CC",
		InstallNetwork: biz.InstallNetwork{Address: "10.0.0.10/24", Gateway: "10.0.0.1", DNS: []string{"9.9.9.9", "1.1.1.1"}},
	}
}

func fileBody(t *testing.T, files []file, path string) string {
	t.Helper()
	for _, f := range files {
		if f.Path == path {
			return f.body
		}
	}
	t.Fatalf("no file %s", path)
	return ""
}

func TestNetworkFilesProduction(t *testing.T) {
	files, err := networkFiles(prodMachine(), nil)
	if err != nil {
		t.Fatal(err)
	}
	prod := fileBody(t, files, prodNetworkPath)
	for _, want := range []string{"MACAddress=__PROD_MAC__", "Address=10.0.0.10/24", "Gateway=10.0.0.1", "DNS=9.9.9.9\nDNS=1.1.1.1"} {
		if !strings.Contains(prod, want) {
			t.Errorf("prod unit missing %q:\n%s", want, prod)
		}
	}
	prov := fileBody(t, files, provNetworkPath)
	if !strings.Contains(prov, "MACAddress=52:54:00:aa:bb:cc") || !strings.Contains(prov, "Unmanaged=yes") {
		t.Errorf("prov unit = %s", prov)
	}
}

func TestNetworkFilesDNSFallbackAndUnset(t *testing.T) {
	m := prodMachine()
	m.InstallNetwork.DNS = nil
	files, err := networkFiles(m, []string{"8.8.8.8"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fileBody(t, files, prodNetworkPath), "DNS=8.8.8.8") {
		t.Error("profile DefaultDNS not used as fallback")
	}
	m.InstallNetwork = biz.InstallNetwork{}
	if files, err := networkFiles(m, []string{"8.8.8.8"}); err != nil || len(files) != 0 {
		t.Errorf("unset network: files=%v err=%v", files, err)
	}
}

func TestNetworkFilesRejectInjection(t *testing.T) {
	cases := map[string]func(*biz.Machine){
		"newline address": func(m *biz.Machine) { m.InstallNetwork.Address = "10.0.0.10/24\nDNS=6.6.6.6" },
		"gateway":         func(m *biz.Machine) { m.InstallNetwork.Gateway = "10.0.0.1\n[Link]" },
		"dns":             func(m *biz.Machine) { m.InstallNetwork.DNS = []string{"__PROD_MAC__"} },
		"mac":             func(m *biz.Machine) { m.MAC = "52:54:00:aa:bb:cc\nX=1" },
	}
	for name, mutate := range cases {
		m := prodMachine()
		mutate(m)
		if _, err := networkFiles(m, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
