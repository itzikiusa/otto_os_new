package apiclient

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/sqlast"
	"strings"
	"testing"
	"time"
)

type assertionMatcher struct {
	ctx          context.Context
	pattern, hay string
	matched      bool
	err          error
	calls        int
}

func (m *assertionMatcher) IsMatch(ctx context.Context, p, h string) (bool, error) {
	m.ctx = ctx
	m.pattern = p
	m.hay = h
	m.calls++
	return m.matched, m.err
}
func TestAssertionMatcherContextAndErrorIdentity(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := map[string]any{"kind": "body_text", "op": "matches", "value": `^\w+$`}
	m := &assertionMatcher{matched: true}
	got, err := EvalAssertionWithMatcher(ctx, m, a, StepOutcome{BodyText: "日本語"})
	if err != nil || !got.Passed || m.ctx != ctx || m.pattern != `^\w+$` || m.hay != "日本語" || m.calls != 1 {
		t.Fatal(got, err, m)
	}
	m.err = &sqlast.RegexError{Message: "invalid regular expression"}
	got, err = EvalAssertionWithMatcher(ctx, m, a, StepOutcome{BodyText: "日本語"})
	if err != nil || got.Passed || got.Desc != `Body matches "^\w+$": invalid regular expression` {
		t.Fatal(got, err)
	}
	m.err = context.DeadlineExceeded
	_, err = EvalAssertionWithMatcher(ctx, m, a, StepOutcome{BodyText: "日本語"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	_, err = EvalAssertionWithMatcher(ctx, nil, a, StepOutcome{BodyText: "日本語"})
	if !errors.Is(err, ErrRegexUnavailable) {
		t.Fatal(err)
	}
	m.err = nil
	m.calls = 0
	got, err = EvalAssertionWithMatcher(ctx, m, map[string]any{"kind": "json_path", "op": "matches", "path": "absent", "value": "x"}, StepOutcome{})
	if err != nil || got.Passed || m.calls != 0 {
		t.Fatal(got, err, m.calls)
	}
}

// This fixture requires the coordinator-built real leaf. A missing binary is a
// failed obligation, never a skipped or substituted semantic compatibility test.
func realAssertionMatcher(t *testing.T) *sqlast.Client {
	t.Helper()
	binary := os.Getenv("OTTO_SQL_AST_TEST_BINARY")
	if binary == "" {
		t.Fatal("OTTO_SQL_AST_TEST_BINARY must name the actual compiled shared Rust worker")
	}
	client, err := sqlast.NewClient(sqlast.ClientOptions{Executable: binary, RequestTimeout: 3 * time.Second, IdleTimeout: time.Minute, QueueCapacity: 8})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return client
}
func TestAssertionActualRustAcceptRejectCorpus(t *testing.T) {
	matcher := realAssertionMatcher(t)
	var cases []struct {
		Name, Pattern, Haystack string
		Accept, Match           bool
	}
	raw, err := os.ReadFile("testdata/regex-compat.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			result, err := EvalAssertionWithMatcher(context.Background(), matcher, map[string]any{"kind": "body_text", "op": "matches", "value": c.Pattern}, StepOutcome{BodyText: c.Haystack})
			if err != nil {
				t.Fatal(err)
			}
			if result.Passed != c.Match {
				t.Fatal(result)
			}
			rejected := strings.Contains(result.Desc, ": invalid regular expression")
			if rejected == c.Accept {
				t.Fatal(c.Accept, result)
			}
		})
	}
}
