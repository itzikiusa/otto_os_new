package browser

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"otto/internal/core"
	"strings"
	"testing"
)

func TestReviewCredentialRenameConflict(t *testing.T) {
	s := browserStore(t)
	r, _ := NewCredentialsRepo(s)
	ctx := context.Background()
	_, e := r.Create(ctx, newCredential("w", "example.com", "alice", "a"))
	if e != nil {
		t.Fatal(e)
	}
	b, e := r.Create(ctx, newCredential("w", "example.com", "bob", "b"))
	if e != nil {
		t.Fatal(e)
	}
	name := "alice"
	_, e = r.Update(ctx, b.ID, CredentialPatch{Username: &name})
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict || ce.Detail != "a credential for this domain and username already exists" {
		t.Fatalf("source Conflict expected, got %#v", e)
	}
}

// SQLx's String type check applies to every FromRow String, including Option
// fields; the original title regression must not become a title-only fix.
func TestReviewSQLiteTextContractEveryColumn(t *testing.T) {
	s := browserStore(t)
	for _, table := range []struct {
		name       string
		columns    int
		boolColumn int
		scan       func(rowScanner) error
	}{
		{"tabs", 6, -1, func(row rowScanner) error { _, e := scanTab(row); return e }},
		{"annotations", 10, -1, func(row rowScanner) error { _, e := scanAnnotation(row); return e }},
		{"credentials", 9, 5, func(row rowScanner) error { _, e := scanCredential(row); return e }},
	} {
		for column := 0; column < table.columns; column++ {
			if column == table.boolColumn {
				continue
			}
			for _, expression := range []string{"CAST(x'ff' AS TEXT)", "x'6162'", "7", "1.5"} {
				t.Run(fmt.Sprintf("%s/%d/%s", table.name, column, expression), func(t *testing.T) {
					fields := make([]string, table.columns)
					for i := range fields {
						fields[i] = "'valid'"
					}
					if table.boolColumn >= 0 {
						fields[table.boolColumn] = "1"
					}
					fields[column] = expression
					if err := table.scan(s.Reader.QueryRow("SELECT " + strings.Join(fields, ","))); err == nil {
						t.Fatal("source String decoded invalid SQLite storage/value")
					}
				})
			}
		}
	}
	// NULL is accepted only for source Option<String>; valid text stays byte exact.
	var required string
	var optional *string
	if err := (sqliteText{required: &required}).Scan(nil); err == nil {
		t.Fatal("String accepted NULL")
	}
	if err := (sqliteText{nullable: &optional}).Scan(nil); err != nil || optional != nil {
		t.Fatal(optional, err)
	}
	for _, value := range []string{"", "café\x00世界"} {
		if err := (sqliteText{required: &required}).Scan(value); err != nil || required != value {
			t.Fatal(required, err)
		}
		if err := (sqliteText{nullable: &optional}).Scan(value); err != nil || optional == nil || *optional != value {
			t.Fatal(optional, err)
		}
	}
}
func TestReviewRejectMalformedSQLiteStrings(t *testing.T) {
	for _, value := range []string{"CAST(x'ff' AS TEXT)", "x'6162'"} {
		t.Run(value, func(t *testing.T) {
			s := browserStore(t)
			r, _ := NewTabsRepo(s)
			ctx := context.Background()
			v, e := r.Create(ctx, NewTab{WorkspaceID: "w", URL: "u"})
			if e != nil {
				t.Fatal(e)
			}
			e = s.WithWrite(ctx, func(tx *sql.Tx) error {
				_, e := tx.ExecContext(ctx, "UPDATE browser_tabs SET title="+value+" WHERE id=?", v.ID)
				return e
			})
			if e != nil {
				t.Fatal(e)
			}
			got, ok, e := r.Get(ctx, v.ID)
			var ce core.Error
			if !errors.As(e, &ce) || ce.Kind != core.Internal {
				t.Fatalf("source String decode must fail, got title=%q found=%v err=%#v", got.Title, ok, e)
			}
		})
	}
}
