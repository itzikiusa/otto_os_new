package product

import (
	"path/filepath"
	"strings"
)

// Preserve the captured root's spelling: cleaning a symlink/.. root changes
// the path the source PathBuf::join sends to the filesystem. Only relative
// untrusted components are normalized by confineDeletionJoin.
func joinCapturedProductPath(root, relative string) string {
	if relative == "" {
		return root
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(root, sep) {
		return root + relative
	}
	return root + sep + relative
}
func capturedProductParent(path string) string {
	i := strings.LastIndexByte(path, byte(filepath.Separator))
	if i == 0 {
		return string(filepath.Separator)
	}
	if i < 0 {
		return ""
	}
	return path[:i]
}
func AttachmentStorageRoot(dataDir string) string {
	return joinCapturedProductPath(dataDir, AttachmentRoot)
}
func MockupAssistStorageRoot(dataDir string) string {
	return joinCapturedProductPath(dataDir, "product/mockup_assist")
}
