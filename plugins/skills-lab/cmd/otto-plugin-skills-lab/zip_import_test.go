package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/itzikiusa/otto-plugin-skills-lab/internal/skillzip"
	"github.com/itzikiusa/otto-plugin-skills-lab/internal/workertelemetry"
)

func TestZIPImportWireUsesBoundedMeasurement(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	member, err := writer.Create("test-skill/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write([]byte("# example")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "package"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "archive.zip"), data.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data.Bytes())
	frame := request{
		Version: 1,
		Input: operationInput{
			Path: dir, Operation: "zip_import", ArchiveSHA256: hex.EncodeToString(digest[:]),
			NameOverride: "override-name",
		},
		Telemetry: json.RawMessage(`{"traceparent":"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}`),
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	var reply bytes.Buffer
	if err := serve(bytes.NewReader(append(raw, '\n')), &reply); err != nil {
		t.Fatal(err)
	}
	var value struct {
		Version   int                         `json:"version"`
		Output    skillzip.Result             `json:"output"`
		Telemetry workertelemetry.Measurement `json:"telemetry"`
	}
	if err := json.Unmarshal(reply.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	if value.Version != 1 || value.Output.Name != "override-name" || value.Output.Files != 1 ||
		value.Output.ArchiveSHA256 != frame.Input.ArchiveSHA256 || value.Output.ExpandedBytes != 9 ||
		value.Telemetry.Outcome != "ok" || value.Telemetry.DurationNS <= 0 || bytes.Contains(reply.Bytes(), []byte(dir)) {
		t.Fatalf("unexpected ZIP worker reply: %s", reply.Bytes())
	}
}
