//go:build scriptcandidate

package scripts

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func jsonWhole(raw []byte) (any, error) {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	err := decoder.Decode(&value)
	return value, err
}
func TestCandidateConfinedFullSourceCorpus(t *testing.T) {
	rows, err := loadCandidateCorpus()
	if err != nil {
		t.Fatal(err)
	}
	executable := explicitCandidateBinary(t, "OTTO_SCRIPT_CANDIDATE")
	runner, err := NewConfined(ConfinedOptions{Executable: executable, TemporaryDirectory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	for _, row := range rows {
		t.Run(row.ID, func(t *testing.T) {
			started := time.Now()
			out, runErr := runner.Run(ctx, Job{Kind: row.Kind, Code: row.Code, Context: row.Context})
			elapsed := time.Since(started)
			actual, marshalErr := json.Marshal(out)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			// These fixtures contain synthetic requests only. Always retain complete
			// expected/actual outcomes, including mismatches, rather than selected fields.
			record, _ := json.Marshal(struct {
				ID               string `json:"id"`
				ElapsedNS        int64  `json:"elapsed_ns"`
				Expected, Actual json.RawMessage
				HostError        string `json:"host_error"`
			}{row.ID, elapsed.Nanoseconds(), row.Expected, actual, errorText(runErr)})
			t.Logf("candidate-source-diff %s", record)
			if runErr != nil {
				t.Errorf("confined host failed: %v", runErr)
				return
			}
			expectedValue, err := jsonWhole(row.Expected)
			if err != nil {
				t.Fatal(err)
			}
			actualValue, err := jsonWhole(actual)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(actualValue, expectedValue) {
				t.Errorf("whole candidate outcome differs from frozen source; see retained record")
			}
		})
	}
}
func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
