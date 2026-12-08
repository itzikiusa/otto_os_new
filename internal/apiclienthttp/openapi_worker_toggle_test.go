package apiclienthttp

import (
	"path/filepath"
	"testing"
	"time"
)

func TestToggledOpenAPIExporterDisabledAndMissingDirRollback(t *testing.T) {
	if exp := NewToggledOpenAPIExporter(false, t.TempDir(), time.Second); exp != nil {
		t.Fatal("disabled toggle must return nil for native fallback")
	}
	if exp := NewToggledOpenAPIExporter(true, "", time.Second); exp != nil {
		t.Fatal("empty versionDir must return nil for native fallback")
	}
	if exp := NewToggledOpenAPIExporter(true, filepath.Join(t.TempDir(), "nonexistent"), time.Second); exp != nil {
		t.Fatal("missing versionDir must return nil for native fallback")
	}
	if exp := NewToggledOpenAPIExporter(true, t.TempDir(), time.Second); exp == nil {
		t.Fatal("enabled toggle with existing dir must return validated exporter")
	}
}
