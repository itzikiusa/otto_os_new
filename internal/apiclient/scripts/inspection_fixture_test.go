package scripts

import (
	"encoding/json"
	"testing"
)

// Pure fixture validation, no child/syscall/VM. Root observes this RED before
// parser implementation. Numeric PID comes only from private Runner.started.
func TestOwnedInspectionRecordRequiresOwnedPIDAndCompleteMetadata(t *testing.T) {
	raw := []byte(`{"pid":12345,"setup":true,"image_match":true,"env_marker":false,"sentinel_fds":0,"fd_count":4,"errno":0}`)
	result, err := decodeOwnedInspection(raw, 12345)
	if err != nil || result.PID != 12345 || !result.ImageMatch || result.EnvMarker || result.SentinelFDs != 0 || result.FDCount != 4 {
		t.Fatal("valid bounded owned observation rejected", result, err)
	}
	for _, tc := range []struct {
		name string
		raw  string
		pid  int
	}{
		{"foreign_pid", string(raw), 99999},
		{"nonpositive_owner", string(raw), 0},
		{"duplicate_pid", `{"pid":12345,"pid":12345,"setup":true,"image_match":true,"env_marker":false,"sentinel_fds":0,"fd_count":4,"errno":0}`, 12345},
		{"missing_field", `{"pid":12345,"setup":true,"image_match":true,"env_marker":false,"sentinel_fds":0,"fd_count":4}`, 12345},
		{"unknown_sensitive_field", `{"pid":12345,"setup":true,"image_match":true,"env_marker":false,"sentinel_fds":0,"fd_count":4,"errno":0,"raw_environment":"MUST_NOT_LOG"}`, 12345},
		{"negative_fd_count", `{"pid":12345,"setup":true,"image_match":true,"env_marker":false,"sentinel_fds":0,"fd_count":-1,"errno":0}`, 12345},
		{"fd_bound", `{"pid":12345,"setup":true,"image_match":true,"env_marker":false,"sentinel_fds":0,"fd_count":4097,"errno":0}`, 12345},
		{"impossible_matches", `{"pid":12345,"setup":true,"image_match":true,"env_marker":false,"sentinel_fds":5,"fd_count":4,"errno":0}`, 12345},
		{"setup_refusal", `{"pid":12345,"setup":false,"image_match":false,"env_marker":false,"sentinel_fds":0,"fd_count":0,"errno":1}`, 12345},
		{"errno_with_success", `{"pid":12345,"setup":true,"image_match":true,"env_marker":false,"sentinel_fds":0,"fd_count":4,"errno":1}`, 12345},
		{"null_bool", `{"pid":12345,"setup":true,"image_match":true,"env_marker":null,"sentinel_fds":0,"fd_count":4,"errno":0}`, 12345},
		{"trailing_record", string(raw) + `{}`, 12345},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeOwnedInspection([]byte(tc.raw), tc.pid); err == nil {
				t.Fatal("ambiguous/unowned/private-data record accepted")
			}
		})
	}
}
func TestOwnedInspectionRecordSeparatesPositiveAndNegativeObservations(t *testing.T) {
	for _, positive := range []bool{false, true} {
		fds := 0
		if positive {
			fds = 1
		}
		raw, _ := json.Marshal(map[string]any{"pid": 12345, "setup": true, "image_match": true, "env_marker": positive, "sentinel_fds": fds, "fd_count": 4, "errno": 0})
		result, err := decodeOwnedInspection(raw, 12345)
		if err != nil || result.EnvMarker != positive || result.SentinelFDs != fds {
			t.Fatal("positive control was normalized to absence", result, err)
		}
	}
}
