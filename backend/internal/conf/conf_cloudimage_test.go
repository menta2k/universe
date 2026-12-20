package conf

import "testing"

func TestCloudImageConfig(t *testing.T) {
	c, err := Load(writeTemp(t, validYAML()))
	if err != nil {
		t.Fatal(err)
	}
	if c.BootFiles.CloudImage != (CloudImageFiles{}) {
		t.Errorf("not off by default: %+v", c.BootFiles.CloudImage)
	}
	c, err = Load(writeTemp(t, validYAML()+`
boot_files:
  cloud_image:
    enabled: true
    base_url: "https://mirror.example/minimal/releases"
    archive_url: "http://mirror.example/ubuntu"
    signing_key_file: "/etc/netbootd/image.asc"
    archive_key_file: "/etc/netbootd/archive.asc"
`))
	if err != nil {
		t.Fatal(err)
	}
	want := CloudImageFiles{Enabled: true, BaseURL: "https://mirror.example/minimal/releases",
		ArchiveURL: "http://mirror.example/ubuntu", SigningKeyFile: "/etc/netbootd/image.asc",
		ArchiveKeyFile: "/etc/netbootd/archive.asc"}
	if c.BootFiles.CloudImage != want {
		t.Errorf("parsed %+v", c.BootFiles.CloudImage)
	}
	for name, line := range map[string]string{
		"http image URL":         `base_url: "http://mirror.example/x"`,
		"image URL without host": `base_url: "https:///x"`,
		"archive scheme":         `archive_url: "ftp://mirror.example/ubuntu"`,
		"relative image key":     `signing_key_file: "image.asc"`,
		"relative archive key":   `archive_key_file: "../archive.asc"`,
	} {
		if _, err := Load(writeTemp(t, validYAML()+"\nboot_files:\n  cloud_image:\n    "+line+"\n")); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
