package sqlutil

import (
	"strings"
	"testing"
)

func TestRowLimitSourceCorpus(t *testing.T) {
	offset := uint64(50)
	r := InjectRowLimit("SELECT * FROM t;", 25, &offset)
	if r.SQL != "SELECT * FROM t LIMIT 25 OFFSET 50" || !r.Limited {
		t.Fatal(r)
	}
	for _, sql := range []string{"SELECT * FROM t LIMIT ALL", "SELECT * FROM t LIMIT\n2", "SELECT * FROM t LIMIT /*x*/ (2)", "SELECT * FROM t FETCH FIRST 2 ROWS ONLY", "SELECT * FROM t FOR KEY SHARE", "SELECT * FROM a UNION SELECT * FROM b", "SELECT * FROM t FORMAT JSON", "SHOW TABLES", "EXPLAIN SELECT 1", "WITH x AS (SELECT 1) DELETE FROM t", "SELECT 1; SELECT 2", "SELECT 'unterminated", "SELECT x #comment"} {
		r := InjectRowLimit(sql, 3, &offset)
		if r.SQL != sql || r.Limited {
			t.Fatalf("rewrote %s %#v", sql, r)
		}
	}
	for _, sql := range []string{"SELECT 'LIMIT ALL' AS note FROM t", "SELECT `limit` FROM t", "SELECT id /* LIMIT (2) */ FROM t", "--pick\nSELECT * FROM t", "WITH x AS(SELECT 1) SELECT * FROM x", "(SELECT * FROM t)", "SELECT rate_limit FROM t"} {
		r := InjectRowLimit(sql, 3, nil)
		if !r.Limited || r.SQL != sql+" LIMIT 3" {
			t.Fatal(sql, r)
		}
	}
	if r := InjectRowLimit("SELECT id FROM t -- comment", 3, nil); r.SQL != "SELECT id FROM t -- comment\nLIMIT 3" {
		t.Fatal(r)
	}
}
func TestRunRoutingIsNotReadAuthorization(t *testing.T) {
	if !ReadClassOf(Postgres, "WITH x AS (DELETE FROM t RETURNING *) SELECT * FROM x", nil).ReturnsRows() {
		t.Fatal("sourcePGwith returns rows even when modifying")
	}
	if ReadClassOf(Mysql, "WITH x AS (SELECT 1) SELECT * FROM x", nil).ReturnsRows() {
		t.Fatal("missing proof accepted")
	}
	if !ReadClassOf(Mysql, "WITH x AS (SELECT 1) SELECT * FROM x", func(Dialect, string) bool { return true }).ReturnsRows() {
		t.Fatal("provenmysqlcte")
	}
	if ReadClassOf(Clickhouse, "SELECT 'unterminated", nil).ReturnsRows() {
		t.Fatal("invalidCHlex")
	}
	if !ReadClassOf(Clickhouse, "((SELECT 1))", nil).ReturnsRows() {
		t.Fatal("CHparentheses")
	}
}
func TestSessionRetirementSourceConservativeRules(t *testing.T) {
	for _, sql := range []string{"SET x=1", "-- c\nUSE db", "CALL p()", "SELECT x INTO @v", "SELECT @v := 1", "CREATE TEMP TABLE t(x int)", "SELECT get_lock('x',1)", "SELECT pg_advisory_lock(1)", "SELECT set_config('x','y',false)"} {
		if !LeavesSessionState(sql) {
			t.Fatal(sql)
		}
	}
	if LeavesSessionState("SELECT id FROM t") {
		t.Fatal("ordinary select")
	}
	if FirstKeyword(" /* a */ -- b\n select1") != "SELECT" || FirstKeyword("(SELECT 1)") != "" {
		t.Fatal("sourcekeywordscanner")
	}
	tokens, e := Lex("SELECT 'limit', `offset`, --comment\n x")
	if e != nil || len(tokens) == 0 || strings.Contains(tokens[1].Text, "SELECT") {
		t.Fatal(tokens, e)
	}
}

func TestClickHouseBackslashIdentifierQuotesAreRejectedBySourceTokenizer(t *testing.T) {
	for _, sql := range []string{"SELECT `a\\`b` FROM t", `SELECT "a\"b" FROM t`} {
		if ReadClassOf(Clickhouse, sql, nil).ReturnsRows() {
			t.Fatal(sql)
		}
	}
}

func TestLexRejectsInvalidUTF8InsideQuotedOrCommentRegions(t *testing.T) {
	for _, s := range []string{"SELECT '" + string([]byte{255}) + "'", "SELECT 1 --" + string([]byte{255})} {
		if _, e := Lex(s); e == nil {
			t.Fatal("accepted invalid UTF8")
		}
	}
}
