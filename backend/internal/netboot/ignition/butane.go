package ignition

import (
	"encoding/json"
	"fmt"
	"strings"

	butane "github.com/coreos/ignition/v2/butane/config"
	"github.com/coreos/ignition/v2/butane/config/common"
)

// Butane documents are built as Go values and JSON-encoded (JSON is valid
// YAML), so no operator-supplied value is ever spliced into YAML text.
const (
	butaneVariant = "flatcar"
	butaneVersion = "1.1.0" // emits Ignition spec 3.4.0 (research R4)
)

type butaneDoc struct {
	Variant  string       `json:"variant"`
	Version  string       `json:"version"`
	Ignition *ignitionSec `json:"ignition,omitempty"`
	Passwd   *passwd      `json:"passwd,omitempty"`
	Storage  *storage     `json:"storage,omitempty"`
	Systemd  *systemd     `json:"systemd,omitempty"`
}

type ignitionSec struct {
	Config struct {
		Merge []source `json:"merge,omitempty"`
	} `json:"config"`
}

type passwd struct {
	Users []user `json:"users"`
}

type user struct {
	Name              string   `json:"name"`
	Groups            []string `json:"groups,omitempty"`
	SSHAuthorizedKeys []string `json:"ssh_authorized_keys,omitempty"`
	PasswordHash      *string  `json:"password_hash,omitempty"`
}

type storage struct {
	Disks       []disk       `json:"disks,omitempty"`
	Filesystems []filesystem `json:"filesystems,omitempty"`
	Files       []file       `json:"files,omitempty"`
	Links       []link       `json:"links,omitempty"`
}

// disk, partition and filesystem describe the data disk (003, research R2).
type disk struct {
	Device     string      `json:"device"`
	WipeTable  *bool       `json:"wipe_table,omitempty"`
	Partitions []partition `json:"partitions,omitempty"`
}

type partition struct {
	Number  int    `json:"number"`
	Label   string `json:"label,omitempty"`
	SizeMiB *int   `json:"size_mib,omitempty"`
}

type filesystem struct {
	Device         string `json:"device"`
	Format         string `json:"format"`
	Label          string `json:"label,omitempty"`
	Path           string `json:"path,omitempty"`
	WipeFilesystem *bool  `json:"wipe_filesystem,omitempty"`
	WithMountUnit  *bool  `json:"with_mount_unit,omitempty"`
}

type link struct {
	Path      string `json:"path"`
	Target    string `json:"target"`
	Hard      *bool  `json:"hard,omitempty"`
	Overwrite *bool  `json:"overwrite,omitempty"`
}

// file is a storage.files entry. Contents are always given as an explicit
// percent-encoded data URL (never base64 or gzip), so the install script can
// substitute the __PROD_MAC__/__ROOT_DISK_ID__ placeholders in the decoded
// target config with sed.
type file struct {
	Path      string `json:"path"`
	Mode      int    `json:"mode,omitempty"`
	Overwrite *bool  `json:"overwrite,omitempty"`
	Contents  source `json:"contents"`
	body      string // plain contents, for tests
}

type source struct {
	Source       string        `json:"source"`
	Verification *verification `json:"verification,omitempty"`
}

type verification struct {
	Hash string `json:"hash"`
}

type systemd struct {
	Units []unit `json:"units,omitempty"`
}

type unit struct {
	Name     string   `json:"name"`
	Enabled  *bool    `json:"enabled,omitempty"`
	Contents string   `json:"contents,omitempty"`
	Dropins  []dropin `json:"dropins,omitempty"`
}

type dropin struct {
	Name     string `json:"name"`
	Contents string `json:"contents"`
}

func newFile(path string, mode int, body string) file {
	return file{Path: path, Mode: mode, Contents: source{Source: dataURL(body)}, body: body}
}

func ptr[T any](v T) *T { return &v }

// dataURL percent-encodes everything but RFC 3986 unreserved characters, so
// "__PLACEHOLDER__" tokens stay literal in the encoded form.
func dataURL(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s)*3/2 + 6)
	b.WriteString("data:,")
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' ||
			c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// translate turns a Butane document into Ignition JSON. Any report entry,
// warning or error, fails the render: a partial or ambiguous document is
// never served (FR-013, research R4).
func translate(doc butaneDoc) (string, error) {
	doc.Variant, doc.Version = butaneVariant, butaneVersion
	src, err := json.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("encode butane: %w", err)
	}
	out, rpt, err := butane.TranslateBytes(src, common.TranslateBytesOptions{
		TranslateOptions: common.TranslateOptions{NoResourceAutoCompression: true},
		Pretty:           true,
	})
	if err != nil {
		return "", fmt.Errorf("translate butane: %w", err)
	}
	if len(rpt.Entries) > 0 {
		return "", fmt.Errorf("translate butane: %s", rpt.String())
	}
	return string(out), nil
}
