package clickhousetransfer

import "testing"

// Exact completion names are emitted only by successful actual driver paths.
// Native EOS is required just as framed/tagged HTTP termination is required.
func TestExportSpoolAcceptsVerifiedNativeEOSAlongsideHTTP(t *testing.T) {
	for _, completion := range []string{"framed-final-progress", "tagged-http-eof", "native-end-of-stream"} {
		if !verifiedExportCompletion(completion) {
			t.Fatalf("verified driver completion rejected before spool publication: %q", completion)
		}
	}
	for _, completion := range []string{"", "native", "native-end-of-stream ", "native-end-of-stream-error", "Native-End-Of-Stream", "eof", "progress", "framed-final-progress-truncated", "tagged-http-eof-error"} {
		if verifiedExportCompletion(completion) {
			t.Fatalf("unverified driver completion allowed publication: %q", completion)
		}
	}
}
