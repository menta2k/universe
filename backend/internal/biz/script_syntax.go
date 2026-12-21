package biz

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// The script runner makes each script executable and runs it directly, so its
// "#!" line picks the interpreter. A script without one is run by bash.
//
// checkScriptSyntax rejects a shell script that would fail before running a
// single command: one that does not parse, or one saved with Windows line
// endings (the "#!" line then names "bash\r", which does not exist). Scripts
// for other interpreters (python, perl, ...) are not parsed here.
//
// It parses in Go, so the server needs no shell installed to check a script.
func checkScriptSyntax(content []byte) string {
	if bytes.Contains(content, []byte("\r\n")) {
		return "uses Windows line endings (CRLF); save it with Unix line endings (LF)"
	}
	lang, ok := shellVariant(content)
	if !ok {
		return ""
	}
	parser := syntax.NewParser(syntax.Variant(lang))
	_, err := parser.Parse(bytes.NewReader(content), "")
	if err == nil {
		return ""
	}
	msg := err.Error()
	var perr syntax.ParseError
	if errors.As(err, &perr) {
		msg = fmt.Sprintf("line %d: %s", perr.Pos.Line(), perr.Text)
	}
	msg = "is not a valid " + lang.String() + " script: " + msg
	// "<<-" strips leading tabs only. Copying a script from a terminal often
	// turns its tabs into spaces, and the here-document then never ends.
	if strings.Contains(msg, "here-document") && bytes.Contains(content, []byte("<<-")) {
		msg += " (<<- only strips leading tabs: if the script was copied from a terminal, its tabs may have become spaces)"
	}
	return msg
}

// shellVariant reads the "#!" line and reports which shell grammar the script
// uses, or false for an interpreter that is not a shell.
func shellVariant(content []byte) (syntax.LangVariant, bool) {
	if !bytes.HasPrefix(content, []byte("#!")) {
		return syntax.LangBash, true // run by bash
	}
	line, _, _ := bytes.Cut(content[2:], []byte("\n"))
	fields := strings.Fields(string(line))
	if len(fields) == 0 {
		return syntax.LangBash, true
	}
	prog := path.Base(fields[0])
	if prog == "env" { // "#!/usr/bin/env [-S] bash"
		prog = ""
		for _, f := range fields[1:] {
			if !strings.HasPrefix(f, "-") {
				prog = path.Base(f)
				break
			}
		}
	}
	switch prog {
	case "bash":
		return syntax.LangBash, true
	case "sh", "dash", "ash":
		return syntax.LangPOSIX, true
	case "mksh", "ksh":
		return syntax.LangMirBSDKorn, true
	}
	return 0, false
}
