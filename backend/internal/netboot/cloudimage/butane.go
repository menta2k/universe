package cloudimage

import (
	"encoding/json"
	"fmt"
	"strings"

	butane "github.com/coreos/ignition/v2/butane/config"
	"github.com/coreos/ignition/v2/butane/config/common"
)

// The install document is an Ignition config applied by the mirrored Flatcar
// live system (contracts §1, §2). It provisions only the live installer: the
// install script, the files it stages for the target, and the install unit.
// The installed Ubuntu system is configured by the cloud-init seed, never by
// Ignition. Documents are built as Go values and JSON-encoded (JSON is valid
// YAML), so no operator value is ever spliced into YAML text — the same rule
// NB/ignition follows. This package keeps its own small builder so the
// Flatcar path's output cannot change by accident (plan structure decision,
// SC-005).
const (
	butaneVariant = "flatcar"
	butaneVersion = "1.1.0" // emits Ignition spec 3.4.0
)

type butaneDoc struct {
	Variant string   `json:"variant"`
	Version string   `json:"version"`
	Storage *storage `json:"storage,omitempty"`
	Systemd *systemd `json:"systemd,omitempty"`
}

type storage struct {
	Files []file `json:"files,omitempty"`
}

type file struct {
	Path     string `json:"path"`
	Mode     int    `json:"mode,omitempty"`
	Contents source `json:"contents"`
}

type source struct {
	Source string `json:"source"`
}

type systemd struct {
	Units []unit `json:"units,omitempty"`
}

type unit struct {
	Name     string `json:"name"`
	Enabled  *bool  `json:"enabled,omitempty"`
	Contents string `json:"contents,omitempty"`
}

func ptr[T any](v T) *T { return &v }

func newFile(path string, mode int, body string) file {
	return file{Path: path, Mode: mode, Contents: source{Source: dataURL(body)}}
}

// dataURL percent-encodes everything but RFC 3986 unreserved characters, so
// "__PROD_MAC__" tokens survive the round trip and install.sh can replace
// them with sed in the decoded file.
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

// translate turns the Butane document into Ignition JSON. Any report entry,
// warning or error, fails the render: a partial or ambiguous document is
// never served (FR-013).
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
