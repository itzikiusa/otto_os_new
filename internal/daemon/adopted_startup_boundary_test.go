package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"otto/internal/config"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestAdoptedStartupAdmissionIsASealedGoCapability(t *testing.T) {
	field, found := reflect.TypeOf(BootOptions{}).FieldByName("AdoptionAdmission")
	if !found {
		t.Fatal("normal daemon lacks a selected adopted-profile admission boundary")
	}
	if field.Type.Kind() != reflect.Pointer || field.Type.Elem().PkgPath() != "otto/internal/adoption" || field.Type.Elem().Name() != "StartupAdmission" {
		t.Fatal("adopted startup is controlled by a callback/boolean/path instead of sealed persisted admission", field.Type)
	}
}

func TestAdoptedStartupMarkerAndJSONClaimsNeverAuthorizeProfileMutation(t *testing.T) {
	for _, contents := range []string{
		`{"version":1,"generation":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","prepared_sha256":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`,
		`{"adopted":true,"committed":true}`,
		`not-a-qualified-handoff`,
	} {
		t.Run(contents[:min(len(contents), 20)], func(t *testing.T) {
			dir := t.TempDir()
			original := []byte("synthetic-invalid-sqlite-no-real-profile")
			if err := os.WriteFile(filepath.Join(dir, "otto.db"), original, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_ADOPTED_PROFILE"), []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			var options BootOptions
			// Even a decoded nonnil zero-value opaque pointer must NOT become
			// admission. Only the domain constructor can validate real state.
			err := json.Unmarshal([]byte(`{"AdoptionAdmission":{},"adoption_admitted":true}`), &options)
			if err == nil {
				var server *Server
				server, err = NewWithOptions(config.Config{DataDir: dir, Host: "127.0.0.1", Port: 0}, options)
				if err == nil {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					err = server.Run(ctx)
					cancel()
				}
			}
			if err == nil {
				t.Fatal("raw marker/JSON claim admitted normal runtime")
			}
			if _, err := os.Lstat(filepath.Join(dir, "ottod.lock")); !os.IsNotExist(err) {
				t.Fatal("raw adopted claim reached profile lock before validation", err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "otto.db"))
			if err != nil || !bytes.Equal(raw, original) {
				t.Fatal("raw adopted claim reached state mutation", err)
			}
		})
	}
}
