// Package shellkit holds the shell building blocks that the install scripts
// of several OS families share: quoting, stable disk names and the data-disk
// preflight.
package shellkit

import (
	"embed"
	"strings"
	"text/template"
)

//go:embed *.tmpl
var templates embed.FS

// Quote single-quotes s for POSIX shells.
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Templates returns a new template set with the shared scripts and the "shq"
// function, for callers to add their own scripts to.
func Templates() *template.Template {
	return template.Must(template.New("").Funcs(template.FuncMap{"shq": Quote}).ParseFS(templates, "*.tmpl"))
}
