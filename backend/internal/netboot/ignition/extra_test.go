package ignition

import (
	"encoding/json"
	"strings"
	"testing"
)

const extraHeader = "variant: flatcar\nversion: 1.1.0\n"

func TestValidateExtraAccepts(t *testing.T) {
	for name, src := range map[string]string{
		"empty": "",
		"unit": extraHeader + `systemd:
  units:
    - name: hello.service
      enabled: true
      contents: |
        [Service]
        ExecStart=/usr/bin/echo hello
        [Install]
        WantedBy=multi-user.target
`,
		"other user and file": extraHeader + `passwd:
  users:
    - name: ops
storage:
  files:
    - path: /etc/motd.d/site.conf
      contents:
        inline: welcome
`,
	} {
		if err := ValidateExtra(src, "core"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestValidateExtraRejects(t *testing.T) {
	file := func(path string) string {
		return extraHeader + "storage:\n  files:\n    - path: " + path + "\n      contents:\n        inline: x\n"
	}
	unit := func(name, extra string) string {
		return extraHeader + "systemd:\n  units:\n    - name: " + name + "\n" + extra
	}
	cases := []struct {
		name, src, want string
	}{
		{"wrong variant", "variant: fcos\nversion: 1.5.0\n", "variant"},
		{"wrong version", "variant: flatcar\nversion: 1.0.0\n", "version"},
		{"unknown key", extraHeader + "storage:\n  filez: []\n", "line 4"},
		{"not yaml", "variant: [", "YAML"},
		{"core user", extraHeader + "passwd:\n  users:\n    - name: core\n", "core"},
		{"install user", extraHeader + "passwd:\n  users:\n    - name: admin\n", "admin"},
		{"hostname", file("/etc/hostname"), "/etc/hostname"},
		{"network", file("/etc/systemd/network/00-netbootd-x.network"), "00-netbootd-x"},
		{"sshd_config", file("/etc/ssh/sshd_config"), "sshd_config"},
		{"nft rules", file("/var/lib/nftables/rules-save"), "rules-save"},
		{"netbootd dir", file("/opt/netbootd/x"), "/opt/netbootd/x"},
		{"netbootd unit", unit("netbootd-foo.service", ""), "netbootd-foo.service"},
		{"nftables unit", unit("nftables.service", "      enabled: false\n"), "nftables.service"},
		{"sshd socket mask", unit("sshd.socket", "      mask: true\n"), "sshd.socket"},
		{"other network file", file("/etc/systemd/network/00-aaa.network"), "00-aaa.network"},
		{"sshd drop-in dir", file("/etc/ssh/sshd_config.d/10-pw.conf"), "sshd_config.d"},
		{"nftables drop-in", file("/etc/systemd/system/nftables.service.d/off.conf"), "nftables.service.d"},
		{"verified stamp", file("/var/lib/netbootd/verified"), "/var/lib/netbootd/verified"},
		{"remote merge", extraHeader + "ignition:\n  config:\n    merge:\n      - source: https://example.com/x.ign\n", "merge/replace"},
		{"disk layout", extraHeader + "storage:\n  disks:\n    - device: /dev/sda\n      wipe_table: true\n", "disks"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateExtra(tc.src, "admin")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want mention of %q", err, tc.want)
			}
		})
	}
}

func TestValidateExtraSizeLimit(t *testing.T) {
	src := extraHeader + "# " + strings.Repeat("x", 64<<10) + "\n"
	if err := ValidateExtra(src, "core"); err == nil || !strings.Contains(err.Error(), "64 KiB") {
		t.Errorf("err = %v", err)
	}
}

func TestRenderMergesExtra(t *testing.T) {
	in := baseInput()
	in.Profile.ButaneExtra = extraHeader + "systemd:\n  units:\n    - name: hello.service\n      enabled: true\n      contents: |\n        [Service]\n        ExecStart=/usr/bin/true\n        [Install]\n        WantedBy=multi-user.target\n"
	_, install, _ := renderBoth(t, in)
	tgt, _ := install.file(t, targetPath)
	var cfg struct {
		Ignition struct {
			Config struct {
				Merge []struct {
					Source string `json:"source"`
				} `json:"merge"`
			} `json:"config"`
		} `json:"ignition"`
	}
	if err := json.Unmarshal([]byte(tgt), &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Ignition.Config.Merge) != 1 {
		t.Fatalf("merge = %+v", cfg.Ignition.Config.Merge)
	}
	merged := decodeDataURL(t, cfg.Ignition.Config.Merge[0].Source)
	if !strings.Contains(merged, "hello.service") || !strings.Contains(merged, `"version":"3.4.0"`) {
		t.Errorf("merged config = %s", merged)
	}

	in.Profile.ButaneExtra = extraHeader + "storage:\n  files:\n    - path: /etc/hostname\n      contents:\n        inline: evil\n"
	if _, err := RenderInstall(in); err == nil {
		t.Error("render accepted a conflicting snippet")
	}
}
