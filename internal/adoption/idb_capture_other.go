//go:build !darwin && !linux

package adoption

import "os"

func idbCaptureStat(os.FileInfo) (idbCaptureIdentity, error) {
	return idbCaptureIdentity{}, idbCaptureFailure("APFS_capture_platform_unavailable")
}
func idbCaptureOpenRead(string) (*os.File, error) {
	return nil, idbCaptureFailure("APFS_capture_platform_unavailable")
}
func idbCaptureCloneFile(string, string) error {
	return idbCaptureFailure("APFS_clone_backend_unavailable_no_fallback")
}
