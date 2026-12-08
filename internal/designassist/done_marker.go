package designassist

import (
	"os"
	"otto/internal/core"
	"otto/internal/rustutf8"
	"otto/internal/sourcetemp"
	"strings"
)

// The source joins an internal plain filename onto std::env::temp_dir's raw OS
// path. Do not clean the captured root or replace empty/non-UTF8 with UTF8 TMPDIR.
func standardDonePath(root, id string) string {
	name := "otto-design-done-" + id + ".txt"
	if root == "" {
		return name
	}
	if strings.HasSuffix(root, "/") {
		return root + name
	}
	return root + "/" + name
}
func doneMarker(roots sourcetemp.Roots) (string, string) {
	path := standardDonePath(roots.Standard, core.NewID())
	_ = os.WriteFile(path, []byte{}, 0666)
	display := rustutf8.Lossy([]byte(path))
	return path, "\nLAST OF ALL — strictly after every other step above is complete — write your ONE-LINE summary (with its [R…] citations) as plain text to this exact filesystem path: `" + display + "`. Writing this file ends your turn; never write it early.\n"
}
