package sqlutil

import (
	"reflect"
	"testing"
)

func texts(sql string, dialect Dialect) []string {
	out := []string{}
	for _, s := range SplitStatements(sql, dialect) {
		out = append(out, s.Text)
		if sql[s.Start:s.End] != s.Text {
			panic("invalid byte offsets")
		}
	}
	return out
}
func TestSplitSourceCases(t *testing.T) {
	cases := []struct {
		name, sql string
		dialect   Dialect
		want      []string
	}{
		{"plain", "SELECT 1", Generic, []string{"SELECT 1"}},
		{"empty", ";; -- comment\n/* only */", Generic, []string{}},
		{"noise", "/* lead */ SELECT 1 -- trail", Generic, []string{"SELECT 1"}},
		{"internal-comment", "SELECT 1 /* ; */ FROM t; SELECT 2", Generic, []string{"SELECT 1 /* ; */ FROM t", "SELECT 2"}},
		{"strings", "SELECT 'it''s ; ok', \"a;b\"; SELECT ''", Generic, []string{"SELECT 'it''s ; ok', \"a;b\"", "SELECT ''"}},
		{"mysql-escape", `SELECT 'it\'s;ok'; SELECT 2`, Mysql, []string{`SELECT 'it\'s;ok'`, "SELECT 2"}},
		{"mysql-backtick", "SELECT `a;b`; SELECT 2", Mysql, []string{"SELECT `a;b`", "SELECT 2"}},
		{"generic-backtick", "SELECT `a;b`", Generic, []string{"SELECT `a", "b`"}},
		{"hash", "SELECT 1 # x;y", Mysql, []string{"SELECT 1"}},
		{"dash", "SELECT 1 -- x;y\nFROM t; SELECT 2", Generic, []string{"SELECT 1 -- x;y\nFROM t", "SELECT 2"}},
		{"postgres-dollar", "DO $$ BEGIN PERFORM 1; PERFORM 2; END $$; SELECT $1", Postgres, []string{"DO $$ BEGIN PERFORM 1; PERFORM 2; END $$", "SELECT $1"}},
		{"postgres-tag", "SELECT $tag$ x ; y $other$ $tag$; SELECT 2", Postgres, []string{"SELECT $tag$ x ; y $other$ $tag$", "SELECT 2"}},
		{"unicode", "\u2003SELECT 'café ; ☕'; SELECT 'π'", Generic, []string{"SELECT 'café ; ☕'", "SELECT 'π'"}},
		{"clickhouse", "SELECT 'it\\'s;valid', `a; b`, `a\\`;b`; SELECT 2", Clickhouse, []string{"SELECT 'it\\'s;valid', `a; b`, `a\\`;b`", "SELECT 2"}},
		{"procedure", "DELIMITER $$\nCREATE PROCEDURE p() BEGIN SELECT 'x;$$'; SELECT 2; END$$\nDELIMITER ;\nCALL p(); SELECT 3;", Mysql, []string{"CREATE PROCEDURE p() BEGIN SELECT 'x;$$'; SELECT 2; END", "CALL p()", "SELECT 3"}},
		{"directive-in-string", "SELECT 'DELIMITER $$'; /*\nDELIMITER //\n*/ SELECT 2;", Mysql, []string{"SELECT 'DELIMITER $$'", "SELECT 2"}},
		{"quoted-space-delimiter", "DELIMITER 'x y'\nSELECT 1x y\nDELIMITER ;\nSELECT 2;", Mysql, []string{"SELECT 1", "SELECT 2"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := texts(c.sql, c.dialect); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %#v want %#v", got, c.want)
			}
		})
	}
}
func TestIncrementalMysqlModeAndPeek(t *testing.T) {
	sql := `SET sql_mode='NO_BACKSLASH_ESCAPES'; SELECT 'ends\'; SELECT 2;`
	s := NewScanner(sql, Mysql)
	one, ok := s.Next(false)
	if !ok || one.Text != "SET sql_mode='NO_BACKSLASH_ESCAPES'" {
		t.Fatal(one, ok)
	}
	if !s.HasMore(true) || !s.HasMore(true) {
		t.Fatal("peek consumed scanner")
	}
	two, _ := s.Next(true)
	if two.Text != `SELECT 'ends\'` {
		t.Fatal(two)
	}
	three, _ := s.Next(true)
	if three.Text != "SELECT 2" {
		t.Fatal(three)
	}
	if _, ok = s.Next(true); ok {
		t.Fatal("extra statement")
	}
}
func TestQuotedDelimiterPeekRestoresDirective(t *testing.T) {
	for _, d := range []string{"'$$'", "\"$$\"", "`$$`"} {
		s := NewScanner("DELIMITER "+d+"\nSELECT 1$$\nDELIMITER ;\nSELECT 2;", Mysql)
		if !s.HasMore(false) {
			t.Fatal("missing")
		}
		a, _ := s.Next(false)
		b, _ := s.Next(true)
		if a.Text != "SELECT 1" || b.Text != "SELECT 2" {
			t.Fatal(a, b)
		}
	}
}
