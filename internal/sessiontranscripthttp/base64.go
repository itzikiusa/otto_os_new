package sessiontranscripthttp

import "otto/internal/sourcebase64"

// Keep the existing HTTP helper signature; decoding and source diagnostics
// live in the neutral leaf shared with Design Hall. Callers retain trim policy.
func decodeStandardBase64(input string) ([]byte, error) {
	return sourcebase64.DecodeStandard(input)
}
