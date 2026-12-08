package dbviewer

import (
	"reflect"
	"strings"
	"testing"
)

func TestMultiRunClusterRewriteSourceCorpus(t *testing.T) {
	cases := [][2]string{
		{"CREATE TABLE db.t (a Int8) ENGINE = MergeTree ORDER BY a", "CREATE TABLE db.t ON CLUSTER main (a Int8) ENGINE = MergeTree ORDER BY a"},
		{"create table if not exists `my db`.`t` (a Int8) engine=Memory", "create table if not exists `my db`.`t` ON CLUSTER main (a Int8) engine=Memory"},
		{"CREATE OR REPLACE VIEW v AS SELECT 1", "CREATE OR REPLACE VIEW v ON CLUSTER main AS SELECT 1"},
		{"CREATE MATERIALIZED VIEW IF NOT EXISTS db.mv TO db.t AS SELECT 1", "CREATE MATERIALIZED VIEW IF NOT EXISTS db.mv ON CLUSTER main TO db.t AS SELECT 1"},
		{"CREATE DATABASE analytics ENGINE = Atomic", "CREATE DATABASE analytics ON CLUSTER main ENGINE = Atomic"},
		{"CREATE FUNCTION f AS (x) -> x + 1", "CREATE FUNCTION f ON CLUSTER main AS (x) -> x + 1"},
		{"CREATE TABLE t UUID '123' (a Int8) ENGINE=Memory", "CREATE TABLE t UUID '123' ON CLUSTER main (a Int8) ENGINE=Memory"},
		{"ALTER TABLE db.t ADD COLUMN b String", "ALTER TABLE db.t ON CLUSTER main ADD COLUMN b String"},
		{"ALTER TABLE t DELETE WHERE a = 1", "ALTER TABLE t ON CLUSTER main DELETE WHERE a = 1"},
		{"DROP TABLE IF EXISTS db.t SYNC", "DROP TABLE IF EXISTS db.t ON CLUSTER main SYNC"},
		{"DROP TABLE a, db.b", "DROP TABLE a, db.b ON CLUSTER main"},
		{"TRUNCATE TABLE db.t", "TRUNCATE TABLE db.t ON CLUSTER main"},
		{"truncate t", "truncate t ON CLUSTER main"},
		{"RENAME TABLE a TO b, c TO d", "RENAME TABLE a TO b, c TO d ON CLUSTER main"},
		{"EXCHANGE TABLES a AND b", "EXCHANGE TABLES a AND b ON CLUSTER main"},
		{"OPTIMIZE TABLE db.t FINAL", "OPTIMIZE TABLE db.t ON CLUSTER main FINAL"},
		{"DETACH TABLE t", "DETACH TABLE t ON CLUSTER main"},
		{"-- ON CLUSTER x\nALTER TABLE t COMMENT COLUMN a 'on cluster y'", "-- ON CLUSTER x\nALTER TABLE t ON CLUSTER main COMMENT COLUMN a 'on cluster y'"},
	}
	for _, c := range cases {
		got := RewriteMultiRunCluster(c[0], "main")
		if got.Statement != c[1] || len(got.Injected) != 1 {
			t.Fatal(c[0], got)
		}
	}
	for _, s := range []string{"SELECT * FROM t", "INSERT INTO t VALUES (1)", "WITH x AS (SELECT 1) SELECT * FROM x", "DELETE FROM t WHERE a=1", "SHOW CREATE TABLE t", "UPDATE t SET a=1"} {
		r := RewriteMultiRunCluster(s, "main")
		if r.Statement != s || len(r.Injected) != 0 || len(r.Skipped) != 0 {
			t.Fatal(r)
		}
	}
	for _, s := range []string{"CREATE TABLE t ON CLUSTER other (a Int8) ENGINE=Memory", "CREATE TEMPORARY TABLE t (a Int8)", "CREATE USER bob IDENTIFIED BY 'x'", "DROP TABLE ON CLUSTER main", "TRUNCATE ALL TABLES"} {
		r := RewriteMultiRunCluster(s, "main")
		if r.Statement != s || len(r.Skipped) != 1 {
			t.Fatal(r)
		}
	}
	sql := "CREATE TABLE a (x Int8) ENGINE=Memory;\n-- seed\nINSERT INTO a VALUES (1);\nALTER TABLE a ADD COLUMN y Int8;\nSELECT * FROM a;"
	want := "CREATE TABLE a ON CLUSTER main (x Int8) ENGINE=Memory;\n-- seed\nINSERT INTO a VALUES (1);\nALTER TABLE a ON CLUSTER main ADD COLUMN y Int8;\nSELECT * FROM a;"
	r := RewriteMultiRunCluster(sql, "main")
	if r.Statement != want || !reflect.DeepEqual(r.Injected, []string{"CREATE TABLE a", "ALTER TABLE a"}) || !HasMultiRunClusterDDL(sql) || HasMultiRunClusterDDL("SELECT 1; INSERT INTO a VALUES(1)") {
		t.Fatal(r)
	}
	if r := RewriteMultiRunCluster("DROP TABLE t", "prod-ch"); r.Statement != "DROP TABLE t ON CLUSTER 'prod-ch'" {
		t.Fatal(r)
	}
	for _, c := range []string{"prod-ch.1", "{cluster}", "a_b"} {
		if !validMultiRunClusterName(c) {
			t.Fatal(c)
		}
	}
	for _, c := range []string{"", "a'b", "x; DROP", strings.Repeat("a", 129), "é"} {
		if validMultiRunClusterName(c) {
			t.Fatal(c)
		}
	}
	if got := multiRunClusterLiteral("a'b\\c"); got != `'a\'b\\c'` {
		t.Fatal(got)
	}
}
func TestMultiRunClusterDetectionSourceCorpus(t *testing.T) {
	cases := []struct {
		macro                   string
		rows                    []ClusterRow
		engine, source, cluster string
		candidates              []string
	}{
		{"", []ClusterRow{{"default", 1, 1, 0}, {"test_cluster_two_shards", 2, 2, 0}}, "Atomic", "not_cluster", "", []string{}},
		{"", []ClusterRow{{"default", 1, 1, 0}, {"analytics", 6, 1, 6}}, "Atomic", "system_clusters", "analytics", []string{"analytics"}},
		{"b", []ClusterRow{{"a", 3, 1, 3}, {"b", 3, 1, 3}}, "", "macro", "b", []string{"a", "b"}},
		{"ghost", []ClusterRow{{"a", 3, 1, 3}, {"b", 3, 1, 3}}, "", "ambiguous", "", []string{"a", "b"}},
		{"", []ClusterRow{{"mine", 4, 1, 4}, {"remote_only", 4, 0, 4}}, "", "system_clusters", "mine", []string{"mine"}},
		{"analytics", []ClusterRow{{"analytics", 6, 1, 6}}, "Replicated", "replicated_database", "", []string{}},
		{"analytics", []ClusterRow{{"analytics", 6, 1, 6}}, "Shared", "replicated_database", "", []string{}},
		// Source macro match does not require the listed cluster to pass real-host filtering.
		{" default ", []ClusterRow{{"default", 1, 1, 0}}, "", "macro", "default", []string{}},
	}
	for _, c := range cases {
		got := DecideMultiRunCluster(c.macro, c.rows, c.engine)
		v := ""
		if got.Cluster != nil {
			v = *got.Cluster
		}
		if got.Source != c.source || v != c.cluster || !reflect.DeepEqual(got.Candidates, c.candidates) {
			t.Fatal(c, got)
		}
	}
}
