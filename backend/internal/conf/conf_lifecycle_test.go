package conf

import (
	"strings"
	"testing"
)

func TestLifecycleDefaults(t *testing.T) {
	c, err := Load(writeTemp(t, validYAML()))
	if err != nil {
		t.Fatal(err)
	}
	fc := c.BootFiles.Flatcar
	if fc.UpdateServerURL != "" || fc.PackageDir != "" || !fc.UpdatePayloadsEnabled() {
		t.Errorf("flatcar lifecycle defaults: %+v", fc)
	}
	cc := c.BootFiles.Compose
	if cc.AutoFetch || len(cc.Versions) != 0 || cc.BaseURL != "" {
		t.Errorf("compose defaults: %+v", cc)
	}
}

func TestLifecycleParsed(t *testing.T) {
	y := validYAML() + `
boot_files:
  flatcar:
    update_server_url: "http://nebraska.lan:8000/v1/update/"
    package_dir: "/var/lib/netbootd/nebraska"
    fetch_update_payloads: false
  compose:
    auto_fetch: true
    versions: ["5.8.1"]
    base_url: "https://mirror.example/compose/"
`
	c, err := Load(writeTemp(t, y))
	if err != nil {
		t.Fatal(err)
	}
	fc, cc := c.BootFiles.Flatcar, c.BootFiles.Compose
	if fc.UpdateServerURL != "http://nebraska.lan:8000/v1/update/" || fc.PackageDir != "/var/lib/netbootd/nebraska" ||
		fc.UpdatePayloadsEnabled() {
		t.Errorf("flatcar parsed wrong: %+v", fc)
	}
	if !cc.AutoFetch || len(cc.Versions) != 1 || cc.BaseURL != "https://mirror.example/compose/" {
		t.Errorf("compose parsed wrong: %+v", cc)
	}
}

func TestLifecycleValidation(t *testing.T) {
	cases := map[string]string{
		"update url not /v1/update/": "boot_files:\n  flatcar:\n    update_server_url: \"http://neb:8000/\"\n",
		"update url scheme":          "boot_files:\n  flatcar:\n    update_server_url: \"ftp://neb/v1/update/\"\n",
		"relative package dir":       "boot_files:\n  flatcar:\n    package_dir: \"pkgs\"\n",
		"bad compose version":        "boot_files:\n  compose:\n    versions: [\"latest\"]\n",
		"http compose base":          "boot_files:\n  compose:\n    base_url: \"http://mirror/compose/\"\n",
	}
	for name, extra := range cases {
		_, err := Load(writeTemp(t, validYAML()+extra))
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), "boot_files.") {
			t.Errorf("%s: unhelpful error %v", name, err)
		}
	}
}
