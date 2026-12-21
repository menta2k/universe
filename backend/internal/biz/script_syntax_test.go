package biz

import (
	"strings"
	"testing"
)

func TestCheckScriptSyntax(t *testing.T) {
	// A here-document whose <<- body was indented with spaces (as when a script
	// is copied from a terminal) never ends: the whole rest of the file is
	// swallowed and bash fails with "unexpected end of file".
	spacedHeredoc := "#!/bin/bash\nf() {\n        cat <<-EOF\n                hello\n        EOF\n}\nf\n"
	tabbedHeredoc := "#!/bin/bash\nf() {\n\tcat <<-EOF\n\t\thello\n\tEOF\n}\nf\n"

	cases := []struct {
		name, content string
		wantErr       string // substring; empty means valid
	}{
		{"bash ok", "#!/bin/bash\nset -euo pipefail\n[[ -d /data ]] && echo ok\n", ""},
		{"no shebang is bash", "for i in 1 2; do echo $i; done\n", ""},
		{"env bash ok", "#!/usr/bin/env bash\narr=(a b)\necho ${arr[0]}\n", ""},
		{"tabbed <<- heredoc ok", tabbedHeredoc, ""},
		{"python not parsed", "#!/usr/bin/python3\nif x:\n  print('{')\n", ""},
		{"unclosed if", "#!/bin/bash\nif true; then\necho hi\n", "line "},
		{"unclosed quote", "#!/bin/bash\necho \"hi\n", "not a valid bash script"},
		{"spaced <<- heredoc", spacedHeredoc, "only strips leading tabs"},
		{"bash-only syntax under sh", "#!/bin/sh\narr=(a b)\n", "not a valid posix script"},
		{"crlf", "#!/bin/bash\r\necho hi\r\n", "Windows line endings"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := checkScriptSyntax([]byte(c.content))
			if c.wantErr == "" {
				if got != "" {
					t.Fatalf("valid script rejected: %s", got)
				}
				return
			}
			if !strings.Contains(got, c.wantErr) {
				t.Fatalf("got %q, want it to contain %q", got, c.wantErr)
			}
		})
	}
}

func TestValidateScriptContentRejectsInvalidShell(t *testing.T) {
	fields := map[string]string{}
	validateScriptContent([]byte("#!/bin/bash\nif true; then\n"), 1<<20, fields)
	if !strings.Contains(fields["content"], "not a valid bash script") {
		t.Fatalf("content error = %q", fields["content"])
	}
}
