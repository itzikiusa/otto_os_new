package archive

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"strings"
	"testing"
)

// Original design_blobs_are_archived_best_effort_and_restore_by_hash also
// checks discovery from archive rows; the descriptor leaf exercises the files.
func TestSourceDesignBlobReferencesAreSelectedFromActualRows(t *testing.T) {
	version := fmt.Sprintf("%x", sha256.Sum256([]byte("version-bytes")))
	thumb := fmt.Sprintf("%x", sha256.Sum256([]byte("thumb-bytes")))
	refs := DesignBlobRefs(map[string][]Row{
		"design_versions":  {{"id": "v1", "blob_sha256": version}, {"id": "v2", "blob_sha256": strings.Repeat("0", 64)}},
		"design_artifacts": {{"id": "A", "thumb_blob": thumb}, {"id": "B", "thumb_blob": nil}},
	})
	if len(refs) != 3 {
		t.Fatal(refs)
	}
	for _, ref := range []string{version, thumb, strings.Repeat("0", 64)} {
		if !refs[ref] {
			t.Fatal("referenced blob missing", ref)
		}
	}
}

// Original state_archive/tests.rs: both portable modes must exercise the actual
// SQL exporter; helper-only redaction tests cannot prove excluded auth tables.
func TestSourceExportDropsSecretSettingsHashesAndTokensPortableOrNot(t *testing.T) {
	s := pool(t)
	for _, q := range []string{
		`INSERT INTO settings VALUES('slack_bot_token','"xoxb-plain"')`,
		`INSERT INTO settings VALUES('openai_api_key','"sk-plain"')`,
		`INSERT INTO settings VALUES('mailer','{"smtp":{"password":"smtp-plain"}}')`,
		`INSERT INTO settings VALUES('default_provider','"codex-harmless"')`,
		`INSERT INTO users(id,username,password_hash,is_root,created_at) VALUES('u','name','hash-plain',1,'now')`,
		`INSERT INTO auth_sessions(id,user_id,token_hash,created_at,expires_at,last_seen_at) VALUES('login','u','session-hash-plain','now','later','now')`,
		`INSERT INTO auth_sessions(id,user_id,token_hash,created_at,expires_at,last_seen_at,kind,label,token_prefix) VALUES('api','u','api-hash-plain','now','later','now','api','ci','otto_plain')`,
	} {
		if _, err := s.Writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	e, _ := engine(t, s)
	for _, portable := range []bool{false, true} {
		a, err := e.BuildSnapshot(context.Background(), SnapshotOptions{Portable: portable})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := a.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"xoxb-plain", "sk-plain", "smtp-plain", "hash-plain", "session-hash-plain", "api-hash-plain"} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("portable=%v: fixture credential leaked", portable)
			}
		}
		if !strings.Contains(string(raw), "codex-harmless") {
			t.Fatalf("portable=%v: harmless setting lost", portable)
		}
		if _, exists := a.Records["auth_sessions"]; exists {
			t.Fatalf("portable=%v: auth_sessions exported", portable)
		}
	}
}

func TestSourceMCPProfilesRestoreOntoFreshInstallWithTheirDefault(t *testing.T) {
	ctx := context.Background()
	source := pool(t)
	seedSource(t, source)
	profiles := mcprepo.NewProfiles(source)
	owner := "old-user"
	custom, err := profiles.Create(ctx, mcp.ProfileFields{Name: "Reviewers", Description: "PR tools only", Groups: []string{"git"}, IncludeTools: []string{}, ExcludeTools: []string{}}, &owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = profiles.SetDefault(ctx, custom.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = profiles.Update(ctx, "cloud", mcp.ProfileFields{Name: "Cloud", Description: "AWS only here", Groups: []string{"aws"}, IncludeTools: []string{}, ExcludeTools: []string{}}); err != nil {
		t.Fatal(err)
	}
	if _, err = source.Writer.Exec(`UPDATE sessions SET meta_json=json_object('mcp_profiles',json_array(?)) WHERE id='session'`, custom.ID); err != nil {
		t.Fatal(err)
	}
	src, _ := engine(t, source)
	a, err := src.BuildSnapshot(ctx, SnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := a.Records["mcp_profiles"]; !exists {
		t.Fatal("profile table omitted")
	}
	target := pool(t)
	dst, _ := engine(t, target)
	p, err := dst.PreviewRestore(ctx, a, Abort)
	if err != nil {
		t.Fatal(err)
	}
	for _, conflict := range p.Conflicts {
		if strings.HasPrefix(conflict.Location, "mcp_profiles/") {
			t.Fatal("seeded presets conflicted", conflict)
		}
	}
	if !p.CanRestore {
		t.Fatal(p.Conflicts)
	}
	if _, err = dst.RestoreSnapshot(ctx, a, RestoreOptions{Abort, p.PreviewToken, true}); err != nil {
		t.Fatal(err)
	}
	restored := mcprepo.NewProfiles(target)
	got, err := restored.Get(ctx, custom.ID)
	if err != nil || got.Name != "Reviewers" {
		t.Fatal(got, err)
	}
	def, err := restored.Default(ctx)
	if err != nil || def.ID != custom.ID {
		t.Fatal(def, err)
	}
	var defaults int
	if err = target.Reader.QueryRow(`SELECT COUNT(*) FROM mcp_profiles WHERE is_default=1`).Scan(&defaults); err != nil || defaults != 1 {
		t.Fatal(defaults, err)
	}
	cloud, err := restored.Get(ctx, "cloud")
	if err != nil || cloud.Description != "AWS only here" {
		t.Fatal(cloud, err)
	}
	var raw string
	if err = target.Reader.QueryRow(`SELECT meta_json FROM sessions WHERE id='session'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var meta struct {
		Profiles []string `json:"mcp_profiles"`
	}
	if err = json.Unmarshal([]byte(raw), &meta); err != nil {
		t.Fatal(err)
	}
	resolved, err := restored.Resolve(ctx, meta.Profiles)
	if err != nil || len(resolved) != 1 {
		t.Fatal(resolved, err)
	}
	if resolved[0].ID != custom.ID {
		t.Fatal("session narrowing changed", resolved[0].ID)
	}
	if resolved[0].AllTools {
		t.Fatal("session widened to all tools")
	}
}
