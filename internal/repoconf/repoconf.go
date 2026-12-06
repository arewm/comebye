// Package repoconf reads a repository's .comebye.toml: what the
// repository tells comebye about how its work lands (docs/lifecycle.md).
//
// Only the top-level string keys comebye uses are read, so this is a small
// reader, not a TOML library: a key's line must be `key = "value"` (a basic
// string) or `key = 'value'` (a literal string), with an optional comment
// after it. Other keys and tables are skipped; a key under a table header
// is not a top-level key.
package repoconf

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// File is the file's name at the repository's root.
const File = ".comebye.toml"

// MaxLandCheck caps a land check's length: it is a command line, quoted in
// a prompt.
const MaxLandCheck = 300

// LandCheck returns the file's land_check: the command a landing worker runs
// on its rebased commits before pushing (CI runs the full suite). "" when
// the key is not set. An error says the key is there but unusable (not a
// one-line string, or too long); the caller then falls back as if unset.
func LandCheck(data []byte) (string, error) {
	v, ok, err := topString(string(data), "land_check")
	if err != nil || !ok {
		return "", err
	}
	v = strings.TrimSpace(v)
	switch {
	case v == "":
		return "", nil
	case len(v) > MaxLandCheck:
		return "", fmt.Errorf("%s: land_check is longer than %d bytes", File, MaxLandCheck)
	case strings.ContainsAny(v, "\n\r`") || strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 && r != '\t' }):
		return "", fmt.Errorf("%s: land_check must be one line, with no backticks", File)
	}
	return v, nil
}

// topString finds key among the top-level keys of a TOML document and
// returns its string value.
func topString(doc, key string) (string, bool, error) {
	for n, line := range strings.Split(doc, "\n") {
		t := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if t == "" || t[0] == '#' {
			continue
		}
		if t[0] == '[' {
			return "", false, nil // a table: no more top-level keys
		}
		k, rest, ok := strings.Cut(t, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if len(k) >= 2 && (k[0] == '"' || k[0] == '\'') && k[len(k)-1] == k[0] {
			k = k[1 : len(k)-1]
		}
		if k != key {
			continue
		}
		v, err := tomlString(strings.TrimSpace(rest))
		if err != nil {
			return "", false, fmt.Errorf("%s line %d: %s: %w", File, n+1, key, err)
		}
		return v, true, nil
	}
	return "", false, nil
}

// tomlString reads a one-line basic or literal string, with nothing after
// it but a comment.
func tomlString(s string) (string, error) {
	if s == "" {
		return "", errors.New("no value")
	}
	var v, after string
	switch s[0] {
	case '\'':
		if strings.HasPrefix(s, "'''") {
			return "", errors.New("multi-line strings are not supported")
		}
		end := strings.IndexByte(s[1:], '\'')
		if end < 0 {
			return "", errors.New("unterminated string")
		}
		v, after = s[1:1+end], s[2+end:]
	case '"':
		if strings.HasPrefix(s, `"""`) {
			return "", errors.New("multi-line strings are not supported")
		}
		end := -1
		for i := 1; i < len(s); i++ {
			if s[i] == '\\' {
				i++
				continue
			}
			if s[i] == '"' {
				end = i
				break
			}
		}
		if end < 0 {
			return "", errors.New("unterminated string")
		}
		u, err := strconv.Unquote(s[:end+1])
		if err != nil {
			return "", errors.New("bad escape in string")
		}
		v, after = u, s[end+1:]
	default:
		return "", errors.New("want a quoted string")
	}
	if a := strings.TrimSpace(after); a != "" && a[0] != '#' {
		return "", fmt.Errorf("unexpected %q after the string", a)
	}
	return v, nil
}
