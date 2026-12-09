// Package pathsafe confines user-supplied paths to a root directory.
//
// Two layers:
//   - Clean: lexical validation, portable, fuzz-tested. Rejects absolute paths,
//     NUL bytes, ".." escapes, control characters and over-long input.
//   - OpenBeneath (linux): opens via openat2(RESOLVE_BENEATH|RESOLVE_NO_MAGICLINKS),
//     so the kernel refuses any resolution (including through symlinks) that
//     leaves the root. This closes the check-then-use race of resolving in userspace.
package pathsafe

import (
	"errors"
	"path"
	"strings"
	"unicode/utf8"
)

// MaxPathLen is the longest relative path accepted.
const MaxPathLen = 4096

// ErrUnsafePath is returned for any rejected path.
var ErrUnsafePath = errors.New("unsafe path")

// Clean validates rel and returns it in canonical slash form, relative to the
// root ("." for the root itself). It never touches the filesystem.
func Clean(rel string) (string, error) {
	if len(rel) > MaxPathLen || !utf8.ValidString(rel) {
		return "", ErrUnsafePath
	}
	for _, r := range rel {
		if r == 0 || r < 0x20 || r == 0x7f || r == '\\' {
			return "", ErrUnsafePath
		}
	}
	if strings.HasPrefix(rel, "/") {
		return "", ErrUnsafePath
	}
	c := path.Clean("/" + rel) // anchored clean: ".." cannot climb above "/"
	// Reject any input that tried to climb, even if Clean neutralised it:
	// silently rewriting "../../etc" to "etc" would surprise callers.
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return "", ErrUnsafePath
		}
	}
	c = strings.TrimPrefix(c, "/")
	if c == "" {
		return ".", nil
	}
	return c, nil
}
