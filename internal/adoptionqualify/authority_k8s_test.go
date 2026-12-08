package adoptionqualify

import (
	"context"
	"database/sql"
	"encoding/json"
	"otto/internal/access"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func rebindFixtureAfterMutation(t *testing.T, f fixtureState, mutate func(*sql.DB)) fixtureState {
	t.Helper()
	db := openHistoricalFixtureDatabase(t, f.input.Database)
	assertHistoricalFixtureDatabase(t, db)
	mutate(db)
	assertHistoricalFixtureDatabase(t, db)
	var err error
	manifest := object(t, read(t, f.input.Manifest.Path))
	database := manifest["database"].(map[string]any)
	counts := database["table_rows"].(map[string]any)
	var total int64
	for table := range counts {
		var n int64
		if err = db.QueryRow(`SELECT count(*) FROM "` + strings.ReplaceAll(table, `"`, `""`) + `"`).Scan(&n); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		counts[table] = n
		total += n
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	dbSHA := hashBytes(read(t, f.input.Database))
	database["sha256"] = dbSHA
	f.input.Manifest = put(t, f.input.Manifest.Path, manifest)
	report := object(t, read(t, f.input.MetadataReport.Path))
	report["database_sha256"] = dbSHA
	report["manifest_sha256"] = f.input.Manifest.SHA256
	report["rows"] = total
	report["table_counts_sha256"] = hashBytes(historicalJSON(t, counts))
	f.input.MetadataReport = put(t, f.input.MetadataReport.Path, report)
	f.tree = tree(t, filepath.Dir(f.input.Database))
	return f
}
func TestAuthorityDistinguishesKubernetesScopeFromBrokerScope(t *testing.T) {
	f := rebindFixtureAfterMutation(t, fixture(t), func(db *sql.DB) {
		for _, query := range []string{`INSERT INTO k8s_clusters(id,name,source,context_name,created_by,created_at,updated_at)VALUES('kube-one','Kubernetes','kubeconfig','synthetic-context','alice','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, `INSERT INTO user_feature_grants(user_id,feature,capability)VALUES('alice','kubernetes','view'),('bob','database','view')`} {
			if _, err := db.Exec(query); err != nil {
				t.Fatal(err)
			}
		}
		// Seed the copied source policy as data; opening a current state.Store
		// would upgrade this historical profile before Authority can inspect it.
		policy := access.AccessPolicy{Kind: access.K8sCluster, ResourceID: "kube-one", Mode: access.Enforced, Revision: 2, Rules: []access.AccessRule{{ID: "kube-owner-rule", SubjectKind: access.SubjectUser, SubjectID: "alice", Effect: access.Allow, Operations: []string{"discover"}, GrantableOperations: []string{"discover"}}}}
		if err := access.ValidatePolicy(policy); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(policy)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		result, err := tx.Exec(`UPDATE resource_access_policies SET revision=2 WHERE resource_kind='k8s_cluster' AND resource_id='kube-one' AND mode='enforced' AND revision=1`)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			t.Fatal("synthetic cluster did not get its actual fail-closed policy head", n, err)
		}
		if _, err = tx.Exec(`INSERT INTO resource_access_policy_versions(resource_kind,resource_id,revision,policy_json,actor_user_id,effective_user_id,created_at)VALUES('k8s_cluster','kube-one',2,?,'alice',NULL,'2026-01-01T00:00:00Z')`, string(raw)); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
	})
	snapshot := verify(t, f)
	raw, err := snapshot.Authority(context.Background(), NativeSelection{Windows: []string{"main"}, SourceAPIOrigin: "http://127.0.0.1:7700", TargetAPIOrigin: "http://127.0.0.1:17700"})
	if err != nil {
		t.Fatal(err)
	}
	result := object(t, raw)
	ids := result["ids"].(map[string]any)
	text := func(value any) string {
		array, ok := value.([]any)
		if !ok {
			t.Fatal("missing actual copied identity family")
		}
		values := []string{}
		for _, v := range array {
			values = append(values, v.(string))
		}
		sort.Strings(values)
		return strings.Join(values, ",")
	}
	if text(ids["clusters"]) != "kube-one" {
		t.Fatal("Kubernetes typed keys received broker IDs instead of actual k8s_clusters")
	}
	if text(ids["broker_clusters"]) != "k1,kg" {
		t.Fatal("generic broker selection lost separate actual broker IDs")
	}
	users := result["user_clusters"].(map[string]any)
	if text(users["alice"]) != "kube-one" || text(users["root"]) != "kube-one" || text(users["bob"]) != "" {
		t.Fatal("Kubernetes scope used unrelated Database/workspace broker grants")
	}
	binding := result["selection_entities"].(map[string]any)["brokers"].(map[string]any)
	if binding["kind"] != "broker_clusters" {
		t.Fatal("broker generic selection still aliases Kubernetes identity family")
	}
	assertTree(t, f)
}
