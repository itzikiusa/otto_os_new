package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExplicitSQLWorkerConfigurationDoesNotTouchItsPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-built-yet", "otto-sql-ast")
	t.Setenv("OTTO_SQL_AST_BIN", path)
	if got := Load().SQLWorkerPath; got != path {
		t.Fatalf("explicit SQL worker path = %q, want %q", got, path)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("configuration load touched the worker: %v", err)
	}
}
