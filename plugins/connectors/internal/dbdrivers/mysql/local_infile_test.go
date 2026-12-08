package mysql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"path/filepath"
	"testing"
)

type syntaxCase struct {
	Dialect  sqlast.Dialect  `json:"dialect"`
	SQL      string          `json:"sql"`
	Unescape bool            `json:"unescape"`
	Retain   bool            `json:"retain_partial"`
	Result   json.RawMessage `json:"result"`
}
type syntaxKey struct {
	dialect          sqlast.Dialect
	sql              string
	unescape, retain bool
}
type fixtureSyntax struct {
	cases     []syntaxCase
	raw       map[syntaxKey]json.RawMessage
	overrides map[syntaxKey]*sqlast.Tokens
}

func newFixtureSyntax(t *testing.T) *fixtureSyntax {
	t.Helper()
	data, e := os.ReadFile("testdata/mysql-local-infile.json")
	if e != nil {
		t.Fatal(e)
	}
	var doc struct {
		Cases []syntaxCase `json:"cases"`
	}
	if e = json.Unmarshal(data, &doc); e != nil {
		t.Fatal(e)
	}
	p := &fixtureSyntax{cases: doc.Cases, raw: map[syntaxKey]json.RawMessage{}, overrides: map[syntaxKey]*sqlast.Tokens{}}
	for _, c := range doc.Cases {
		p.raw[syntaxKey{c.Dialect, c.SQL, c.Unescape, c.Retain}] = c.Result
	}
	return p
}
func (p *fixtureSyntax) Parse(context.Context, sqlast.Dialect, string) (*sqlast.Document, error) {
	return nil, errors.New("unrecorded fixture AST request")
}
func (p *fixtureSyntax) Format(context.Context, sqlast.FormatRequest) (string, error) {
	return "", errors.New("unrecorded fixture format request")
}
func (p *fixtureSyntax) Tokenize(_ context.Context, r sqlast.TokenizeRequest) (*sqlast.Tokens, error) {
	key := syntaxKey{r.Dialect, r.SQL, r.Unescape, r.RetainPartial}
	if v := p.overrides[key]; v != nil {
		return v, nil
	}
	raw, ok := p.raw[key]
	if !ok {
		return nil, fmt.Errorf("unrecorded source syntax fixture: %s %q %t/%t", r.Dialect, r.SQL, r.Unescape, r.RetainPartial)
	}
	var out sqlast.Tokens
	if e := json.Unmarshal(raw, &out); e != nil {
		return nil, e
	}
	return &out, nil
}
func (p *fixtureSyntax) addLiteralFixture(t *testing.T, sql, path string) {
	t.Helper()
	for _, d := range []sqlast.Dialect{sqlast.Mysql, sqlast.Generic} {
		v, e := p.Tokenize(context.Background(), sqlast.TokenizeRequest{Dialect: d, SQL: p.cases[0].SQL, Unescape: false, RetainPartial: true})
		if e != nil {
			t.Fatal(e)
		}
		for i := range v.Tokens {
			if v.Tokens[i].Token.Kind == "SingleQuotedString" {
				copy := path
				v.Tokens[i].Token.Text = &copy
				break
			}
		}
		p.overrides[syntaxKey{d, sql, false, true}] = v
	}
}
func TestSourceGeneratedLocalInfileDetectionRetainsPartialTokens(t *testing.T) {
	p := newFixtureSyntax(t)
	want := []bool{true, true, true, false, false, false, true, true, true, true, true}
	for i, expected := range want {
		got, e := RequiresLocalInfile(context.Background(), p, p.cases[i].SQL)
		if e != nil || got != expected {
			t.Fatalf("source case%d got%t error%v want%t", i, got, e, expected)
		}
	}
	for _, i := range []int{22, 24, 25, 26, 27} {
		got, e := RequiresLocalInfile(context.Background(), p, p.cases[i].SQL)
		if e != nil || got {
			t.Fatalf("ordinary source fixture%d got%t error%v", i, got, e)
		}
	}
}
func TestSourceFilenameEscapingAndSessionMode(t *testing.T) {
	for _, tc := range []struct {
		in, want    string
		noBackslash bool
	}{{`a\nb`, "a\nb", false}, {`a\nb`, `a\nb`, true}, {`a\ab`, "aab", false}, {"a''b", "a'b", false}, {`a\%b`, `a\%b`, false}, {`a\_b`, `a\_b`, false}, {`a\0b`, "a\x00b", false}} {
		if got := decodeMySQLFilename(tc.in, '\'', tc.noBackslash); got != tc.want {
			t.Fatalf("decoded%q want%q", got, tc.want)
		}
	}
}

type fixtureFileGrant struct {
	noBackslash bool
	name        string
	data        []byte
	calls       int
}

func (f *fixtureFileGrant) NoBackslashEscapes() bool { return f.noBackslash }
func (f *fixtureFileGrant) AuthorizeLocalInfile(name string, data []byte) error {
	f.calls++
	f.name = name
	f.data = append([]byte(nil), data...)
	return nil
}
func TestAuthorizedLocalInfileReadsOnlyLiteralPrivateFixtureAndBounds(t *testing.T) {
	p := newFixtureSyntax(t)
	path := filepath.Join(t.TempDir(), "fixture.csv")
	if e := os.WriteFile(path, []byte("one,two\n"), 0600); e != nil {
		t.Fatal(e)
	}
	sql := "LOAD DATA LOCAL INFILE '" + path + "' INTO TABLE t"
	p.addLiteralFixture(t, sql, path)
	grant := &fixtureFileGrant{}
	e := authorizeLocalInfile(context.Background(), p, grant, sql, false)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Forbidden || grant.calls != 0 {
		t.Fatal("unauthorized file request reached filesystem/native grant", e)
	}
	if e = authorizeLocalInfile(context.Background(), p, grant, sql, true); e != nil || grant.name != path || string(grant.data) != "one,two\n" || grant.calls != 1 {
		t.Fatal(grant, e)
	}
	grant.noBackslash = true
	if e = authorizeLocalInfile(context.Background(), p, grant, sql, true); e != nil || grant.calls != 2 {
		t.Fatal("server no-backslash mode did not select Generic tokenizer", e)
	}
	oversized := filepath.Join(t.TempDir(), "sparse.csv")
	f, e := os.Create(oversized)
	if e != nil {
		t.Fatal(e)
	}
	if e = f.Truncate(100*1024*1024 + 1); e != nil {
		t.Fatal(e)
	}
	f.Close()
	largeSQL := "LOAD DATA LOCAL INFILE '" + oversized + "' INTO TABLE t"
	p.addLiteralFixture(t, largeSQL, oversized)
	if e = authorizeLocalInfile(context.Background(), p, grant, largeSQL, true); !errors.As(e, &ce) || ce.Kind != core.Invalid || grant.calls != 2 {
		t.Fatal("oversized file was granted", e)
	}
	if e = authorizeLocalInfile(context.Background(), p, grant, p.cases[10].SQL, true); !errors.As(e, &ce) || ce.Kind != core.Invalid || grant.calls != 2 {
		t.Fatal("nonliteral filename was granted", e)
	}
}
