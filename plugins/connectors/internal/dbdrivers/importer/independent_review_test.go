package importer

import "testing"

// Source import.rs:50 uses str.lines(): CRLF terminators are removed before
// serde_json::from_str. A final bare CR is data (JSON whitespace), not a line
// terminator. Keep the exact diagnostic columns distinct.
func TestReviewNDJSONSourceCRLFTerminatorDiagnostic(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"{\"x\":\r\n", "invalid NDJSON: EOF while parsing a value at line 1 column 5"},
		{"{\"x\":\r", "invalid NDJSON: EOF while parsing a value at line 1 column 6"},
		{"\r\n{\"x\":\r\n", "invalid NDJSON: EOF while parsing a value at line 1 column 5"},
	} {
		_, e := ParseRows(NDJSON, []byte(tc.raw))
		if e == nil || e.Error() != tc.want {
			t.Errorf("%q: got%v want%s", tc.raw, e, tc.want)
		}
	}
}
