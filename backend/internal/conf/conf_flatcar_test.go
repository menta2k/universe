package conf

import (
	"strings"
	"testing"
	"time"
)

func TestFlatcarDefaults(t *testing.T) {
	c, err := Load(writeTemp(t, validYAML()))
	if err != nil {
		t.Fatal(err)
	}
	fc := c.BootFiles.Flatcar
	if fc.AutoFetch || len(fc.Channels) != 0 || len(fc.Pinned) != 0 || fc.BaseURL != "" || fc.SigningKeyFile != "" {
		t.Errorf("unexpected flatcar defaults: %+v", fc)
	}
	if c.Boot.Debug || c.Boot.VerifyURL != "" {
		t.Errorf("unexpected boot defaults: %+v", c.Boot)
	}
	if c.Boot.VerifyTimeout.Duration() != 30*time.Minute {
		t.Errorf("verify_timeout = %v", c.Boot.VerifyTimeout)
	}
	if c.Boot.FlatcarInstallTimeout.Duration() != 90*time.Minute {
		t.Errorf("flatcar_install_timeout = %v", c.Boot.FlatcarInstallTimeout)
	}
}

func TestFlatcarConfigParsed(t *testing.T) {
	y := validYAML() + `
boot_files:
  flatcar:
    auto_fetch: true
    channels: [stable, beta]
    pinned:
      - {channel: stable, version: "4757.2.5"}
    base_url: "https://mirror.example/flatcar"
boot:
  debug: true
  verify_url: "http://10.1.0.1:8082"
  verify_timeout: "5m"
  flatcar_install_timeout: "2h"
`
	c, err := Load(writeTemp(t, y))
	if err != nil {
		t.Fatal(err)
	}
	fc := c.BootFiles.Flatcar
	if !fc.AutoFetch || len(fc.Channels) != 2 || fc.Pinned[0].Version != "4757.2.5" || fc.Pinned[0].Channel != "stable" {
		t.Errorf("flatcar parsed wrong: %+v", fc)
	}
	if !c.Boot.Debug || c.Boot.VerifyTimeout.Duration() != 5*time.Minute || c.Boot.FlatcarInstallTimeout.Duration() != 2*time.Hour {
		t.Errorf("boot parsed wrong: %+v", c.Boot)
	}
}

func TestFlatcarConfigValidation(t *testing.T) {
	cases := map[string]string{
		"unknown channel": "boot_files:\n  flatcar:\n    channels: [lts]\n",
		"bad pin version": "boot_files:\n  flatcar:\n    pinned:\n      - {channel: stable, version: \"current\"}\n",
		"bad pin channel": "boot_files:\n  flatcar:\n    pinned:\n      - {channel: edge, version: \"1.2.3\"}\n",
		"zero timeout":    "boot:\n  verify_timeout: \"0s\"\n",
		"neg timeout":     "boot:\n  flatcar_install_timeout: \"-5m\"\n",
		"bad duration":    "boot:\n  verify_timeout: \"soon\"\n",
	}
	for name, extra := range cases {
		_, err := Load(writeTemp(t, validYAML()+extra))
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), "flatcar") && !strings.Contains(err.Error(), "boot.") {
			t.Errorf("%s: unhelpful error %v", name, err)
		}
	}
}
