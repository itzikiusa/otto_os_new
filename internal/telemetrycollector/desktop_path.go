package telemetrycollector

import (
	"os"
	"path/filepath"
	"strings"
)

const desktopWebKitRoot = "/System/Library/Frameworks/WebKit.framework"

// desktopSourceExecutable restores the source sysinfo logical path spelling
// when libproc reports the canonical system-framework executable. The identity
// stored in Basic remains the original native path; this is classifier metadata
// only. An alias requires the actual trusted root and the same filesystem file,
// never a second allowed prefix or a basename/process-name ownership fallback.
func desktopSourceExecutable(path, sourceRoot string) string {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return path
	}
	if strings.HasPrefix(path, sourceRoot+string(filepath.Separator)) {
		return path
	}
	actualRoot, err := filepath.EvalSymlinks(sourceRoot)
	if err != nil || actualRoot == sourceRoot || !strings.HasPrefix(path, actualRoot+string(filepath.Separator)) {
		return path
	}
	relative, err := filepath.Rel(actualRoot, path)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return path
	}
	logical := filepath.Join(sourceRoot, relative)
	actualInfo, err := os.Stat(path)
	if err != nil {
		return path
	}
	sourceInfo, err := os.Stat(logical)
	if err != nil || !os.SameFile(actualInfo, sourceInfo) {
		return path
	}
	return logical
}
