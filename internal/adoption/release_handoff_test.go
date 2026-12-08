package adoption

import (
	"context"
	"crypto/sha512"
	"database/sql"
	"encoding/json"
	"os"
	"otto/internal/state"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func releaseProofFixture(t *testing.T, f preparedFixture, applyRelease bool) preparedFixture {
	t.Helper()
	dbPath := filepath.Join(f.input.SourceProfile, "otto.db")
	if applyRelease {
		db, err := sql.Open("sqlite3", "file:"+dbPath+"?mode=rw&_foreign_keys=on")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		directory := "../state/release_migrations"
		entries, err := os.ReadDir(directory)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			filename := entry.Name()
			version, err := strconv.Atoi(filename[:4])
			if err != nil {
				t.Fatal(err)
			}
			body, err := os.ReadFile(filepath.Join(directory, filename))
			if err != nil {
				t.Fatal(err)
			}
			desc := strings.ReplaceAll(strings.TrimSuffix(filename[5:], ".sql"), "_", " ")
			checksum := sha512.Sum384(body)
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(string(body)); err != nil {
				tx.Rollback()
				t.Fatal(err)
			}
			if _, err := tx.Exec("INSERT INTO _sqlx_migrations(version,description,success,checksum,execution_time) VALUES(?,?,1,?,0)",
				version, desc, checksum[:]); err != nil {
				tx.Rollback()
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	dbSHA := fileSHA(t, dbPath)
	f.input.Manifest = writeArtifact(t, f.input.Manifest.Path, map[string]any{
		"validation_only": true, "ready_for_adoption": false,
		"database": map[string]any{"sha256": dbSHA, "sqlx_schema_version": 259, "integrity": "ok"},
	})
	f.input.Metadata = writeArtifact(t, f.input.Metadata.Path, metadataProof{
		Version: 1, Generation: f.input.Generation, ManifestSHA: f.input.Manifest.SHA256, DatabaseSHA: dbSHA,
		Migrations: 258, Schema: 259, RegistryFingerprint: state.Release0710RegistrySHA256, Passed: true,
	})
	credentials, err := os.ReadFile(f.input.Credentials.Path)
	if err != nil {
		t.Fatal(err)
	}
	var proof map[string]any
	if err := json.Unmarshal(credentials, &proof); err != nil {
		t.Fatal(err)
	}
	proof["database_sha256"] = dbSHA
	f.input.Credentials = writeArtifact(t, f.input.Credentials.Path, proof)
	return f
}

func TestReleaseHandoffPreservesSourcePolicyAndOpaqueAuthority(t *testing.T) {
	ctx := context.Background()
	f := releaseProofFixture(t, sourceFilePreparedFixture(t), true)
	p := prepare(t, f)
	if p.receipt.Version != 3 {
		t.Fatal("older prepared reader could accept incompatible release receipt")
	}
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	finish(t, p, f.input)
	loaded, err := LoadPrepared(ctx, f.input.Destination, p.ReceiptSHA256())
	if err != nil {
		t.Fatal(err)
	}
	a, err := loaded.CommittedStartupAdmission(ctx)
	if err != nil {
		t.Fatal(err)
	}
	release, err := a.UsesReleaseState(ctx, p.ProfileDirectory())
	if err != nil || !release {
		t.Fatalf("copied release lineage missing: %v", err)
	}
	if release, err := a.UsesReleaseState(ctx, f.input.SourceProfile); err == nil || release {
		t.Fatal("original copied source was granted target ownership")
	}
	var fake StartupAdmission
	if release, err := fake.UsesReleaseState(ctx, p.ProfileDirectory()); err == nil || release {
		t.Fatal("zero/forged admission granted release lineage")
	}
	env, err := a.CredentialEnvironment(ctx, p.ProfileDirectory(), []string{"OTTO_SECRETS=keychain", "OTTO_SECRETS_ALLOW_PLAINTEXT=0"})
	if err != nil || strings.Join(env, ",") != "OTTO_SECRETS=file,OTTO_SECRETS_ALLOW_PLAINTEXT=1" {
		t.Fatal("source credential selector was lost or overridden")
	}
}

func TestReleaseHandoffRefusesHistoricalDatabasePosingAsRelease(t *testing.T) {
	f := releaseProofFixture(t, sourceFilePreparedFixture(t), false)
	if _, err := Prepare(context.Background(), f.input); err == nil {
		t.Fatal("claimed release metadata authorized a 196 database")
	}
	if _, err := os.Lstat(f.input.Destination); !os.IsNotExist(err) {
		t.Fatal("unqualified release created a new profile")
	}
}

func TestReleaseHandoffRefusesCredentialSelectorWithoutSourceWitness(t *testing.T) {
	f := releaseProofFixture(t, fixture(t), true)
	if _, err := Prepare(context.Background(), f.input); err == nil {
		t.Fatal("historical encrypted proof silently chose release credential mode")
	}
}
