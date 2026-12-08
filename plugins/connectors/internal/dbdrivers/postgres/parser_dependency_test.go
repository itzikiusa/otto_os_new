package postgres

import (
	"context"
	"errors"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"strings"
	"testing"
)

func TestConstructorRequiresPinnedSQLParser(t *testing.T) {
	if _, e := New(nil); e == nil {
		t.Fatal("missing syntax dependency silently accepted")
	}
}

type unavailableSyntax struct{ sqlast.Parser }

func (unavailableSyntax) Tokenize(context.Context, sqlast.TokenizeRequest) (*sqlast.Tokens, error) {
	return nil, errors.New("private parser fixture unavailable")
}
func TestPagingParserFailureNeverFallsBackToUserExecution(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult { return unsupportedFixture(req) })
	d, e := New(unavailableSyntax{})
	if e != nil {
		t.Fatal(e)
	}
	cfg := f.config()
	ctx := fixtureContext(t)
	defer d.Close(ctx, cfg.CacheKey())
	_, e = d.Run(ctx, cfg, model.QueryRequest{Statement: "SELECT fixture_user_data"})
	if e == nil || !strings.Contains(e.Error(), "private parser fixture unavailable") {
		t.Fatal("source parser failure swallowed", e)
	}
	for _, req := range f.seen() {
		if strings.Contains(req.SQL, "fixture_user_data") {
			t.Fatal("user SQL ran after parser failure", req.SQL)
		}
	}
}
