package bootfiles

import (
	"fmt"
	"regexp"
	"strings"
)

// compareDebVersions orders Debian versions ([epoch:]upstream[-revision]) as
// dpkg does.
func compareDebVersions(a, b string) int {
	ea, ua, ra := splitDebVersion(a)
	eb, ub, rb := splitDebVersion(b)
	if c := compareDebPart(ea, eb); c != 0 {
		return c
	}
	if c := compareDebPart(ua, ub); c != 0 {
		return c
	}
	return compareDebPart(ra, rb)
}

func splitDebVersion(v string) (epoch, upstream, revision string) {
	epoch, upstream, ok := strings.Cut(v, ":")
	if !ok {
		epoch, upstream = "0", v
	}
	if i := strings.LastIndexByte(upstream, '-'); i >= 0 {
		upstream, revision = upstream[:i], upstream[i+1:]
	}
	return epoch, upstream, revision
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// debOrder ranks a character: '~' before the end of the string, letters
// before everything else.
func debOrder(s string, i int) int {
	switch {
	case i >= len(s) || isDigit(s[i]):
		return 0
	case s[i] == '~':
		return -1
	case s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z':
		return int(s[i])
	}
	return int(s[i]) + 256
}

// compareDebPart compares alternating runs of text and numbers.
func compareDebPart(a, b string) int {
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		for i < len(a) && !isDigit(a[i]) || j < len(b) && !isDigit(b[j]) {
			if d := debOrder(a, i) - debOrder(b, j); d != 0 {
				return d
			}
			i, j = i+1, j+1
		}
		na, nb := digits(a, &i), digits(b, &j)
		if len(na) != len(nb) {
			return len(na) - len(nb)
		}
		if c := strings.Compare(na, nb); c != 0 {
			return c
		}
	}
	return 0
}

// digits returns the number at *i without leading zeros and moves past it.
func digits(s string, i *int) string {
	if *i > len(s) {
		*i = len(s)
	}
	start := *i
	for *i < len(s) && isDigit(s[*i]) {
		*i++
	}
	return strings.TrimLeft(s[start:*i], "0")
}

var dependencyRe = regexp.MustCompile(`^([a-z0-9][a-z0-9+.-]+)(?::[a-z0-9-]+)?(?:\s*\((<<|<=|=|>=|>>)\s*([^)\s]+)\s*\))?$`)

// missingDependency returns the first entry of a Depends field that the
// installed versions (name to version) do not satisfy, or "".
func missingDependency(depends string, installed map[string]string) (string, error) {
	for _, entry := range strings.Split(depends, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		found := false
		for _, alt := range strings.Split(entry, "|") {
			m := dependencyRe.FindStringSubmatch(strings.TrimSpace(alt))
			if m == nil {
				return "", fmt.Errorf("dependency %q is not understood", alt)
			}
			have, ok := installed[m[1]]
			found = found || ok && versionSatisfies(have, m[2], m[3])
		}
		if !found {
			return entry, nil
		}
	}
	return "", nil
}

func versionSatisfies(have, op, want string) bool {
	c := compareDebVersions(have, want)
	switch op {
	case "<<":
		return c < 0
	case "<=":
		return c <= 0
	case "=":
		return c == 0
	case ">=":
		return c >= 0
	case ">>":
		return c > 0
	}
	return true
}
