package ccusage

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSourceArgsUseCompactDates(t *testing.T) {
	want := []string{"--yes", "ccusage", "daily", "--json", "--breakdown", "--since", "20260926", "--until", "20261003"}
	if !reflect.DeepEqual(Args("2026-09-26", "2026-10-03"), want) {
		t.Fatal(Args("2026-09-26", "2026-10-03"))
	}
	if Timeout != 120*time.Second {
		t.Fatal(Timeout)
	}
}

func sourceSample(t *testing.T) []TheirCell {
	t.Helper()
	raw, e := os.ReadFile("testdata/source-v20.0.26.json")
	if e != nil {
		t.Fatal(e)
	}
	cells, e := ParseDaily(raw)
	if e != nil {
		t.Fatal(e)
	}
	return cells
}

func TestSourceParseDailyFlattensModelBreakdowns(t *testing.T) {
	c := sourceSample(t)
	if len(c) != 3 || c[0].Day != "2026-10-02" || c[0].Model != "claude-opus-5-5" || c[0].Totals.OutputTokens != 1870352 || c[0].Totals.CacheWriteTokens != 25245942 || c[0].Totals.TotalTokens != 4628+1870352+451398656+25245942 || math.Abs(c[0].Totals.CostUSD-260.93) >= 1e-9 {
		t.Fatal(c)
	}
	if c[2].Model != "(unknown)" || c[2].Day != "2026-10-03" || c[2].Totals.TotalTokens != 30 {
		t.Fatal(c[2])
	}
	missing, e := ParseDaily([]byte(`{"nope":1}`))
	if e != nil || len(missing) != 0 {
		t.Fatal(missing, e)
	}
}

func TestSourceCompareLinesModelsAndFlagsUntracked(t *testing.T) {
	ours := []DailyModelUsage{{Day: "2026-10-02", Provider: "claude", Model: "claude-opus-5-5", InputTokens: 4628, OutputTokens: 600000, CacheReadTokens: 451398656, CacheWriteTokens: 25245942, TotalTokens: 4628 + 600000 + 451398656 + 25245942, CostUSD: 230}}
	d := Compare(ours, sourceSample(t))
	var opus, gpt CcusageDiffRow
	for _, row := range d.Rows {
		if row.Model == "claude-opus-5-5" {
			opus = row
		}
		if row.Model == "gpt-6.1-sol" {
			gpt = row
		}
	}
	if opus.Provider != "claude" || opus.Theirs.OutputTokens-opus.Ours.OutputTokens != 1270352 || gpt.Provider != "untracked" || gpt.Ours != (TokenTotals{}) || len(d.Daily) != 2 || d.Daily[0].Ours.OutputTokens != 600000 || d.TotalsTheirs.InputTokens != 4628+9753786+10 || d.Rows[0].Model != "claude-opus-5-5" {
		t.Fatal(d)
	}
}

func TestAliasesPresenceUnicodeAndSourceNumericSemantics(t *testing.T) {
	raw := []byte(`{"daily":[{"period":null,"date":"2026-10-02T12:00Z","inputTokens":null,"input_tokens":99,"outputTokens":1.9,"cacheReadTokens":-8,"cacheCreationTokens":18446744073709551615,"cost":null,"totalCost":1000000000000000.1,"modelBreakdowns":null,"models":[{"model":"ignored"}]},{"day":"123456789💡","models":[{"modelName":null,"name":"haiku","input_tokens":1e100,"costUSD":-2}]}]}`)
	c, e := ParseDaily(raw)
	if e != nil || len(c) != 2 {
		t.Fatal(c, e)
	}
	if c[0].Day != "2026-10-02" || c[0].Model != "(unknown)" || c[0].Totals.InputTokens != 0 || c[0].Totals.OutputTokens != 1 || c[0].Totals.CacheReadTokens != 0 || c[0].Totals.CacheWriteTokens != math.MaxUint64 || c[0].Totals.TotalTokens != 0 || math.Float64bits(c[0].Totals.CostUSD) != 0x430c6bf526340000 {
		t.Fatal(c[0])
	}
	if c[1].Day != "123456789💡" || c[1].Model != "haiku" || c[1].Totals.InputTokens != math.MaxUint64 || c[1].Totals.CostUSD != -2 {
		t.Fatal(c[1])
	}
	for _, bad := range []string{`{"daily":[]} true`, `{"future":"\ud800"}`, `{"daily":[{"date":"x","inputTokens":1e400}]}`} {
		if _, e := ParseDaily([]byte(bad)); e == nil {
			t.Fatal("accepted invalid Value", bad)
		}
	}
}

func TestCompareProviderFirstSeenOrderingAggregationAndWrapping(t *testing.T) {
	ours := []DailyModelUsage{{Day: "z", Provider: "first", Model: "tie-b", TotalTokens: 2}, {Day: "a", Provider: "later", Model: "tie-b", TotalTokens: 3}, {Day: "a", Provider: "p", Model: "tie-a", TotalTokens: 5}}
	d := Compare(ours, []TheirCell{{Day: "b", Model: "MYTHOS", Totals: TokenTotals{TotalTokens: 1}}, {Day: "b", Model: "HAİKU", Totals: TokenTotals{TotalTokens: 1}}})
	if d.Rows[0].Model != "tie-a" || d.Rows[1].Model != "tie-b" || d.Rows[1].Provider != "first" || d.Daily[0].Day != "a" || d.Daily[1].Day != "b" || d.Daily[2].Day != "z" {
		t.Fatal(d)
	}
	for _, r := range d.Rows {
		if r.Model == "MYTHOS" && r.Provider != "claude" || r.Model == "HAİKU" && r.Provider != "untracked" {
			t.Fatal(r)
		}
	}
	total := TokenTotals{InputTokens: math.MaxUint64, TotalTokens: math.MaxUint64}
	total.Add(TokenTotals{InputTokens: 1, TotalTokens: 1})
	if total.InputTokens != 0 || total.TotalTokens != 0 {
		t.Fatal(total)
	}
}

func TestLocalDTOJSONMatchesSourceDefaultsNullAndU64(t *testing.T) {
	var req CcusageCheckReq
	if e := json.Unmarshal([]byte(`{}`), &req); e != nil || req.Days != nil {
		t.Fatal(req, e)
	}
	if e := json.Unmarshal([]byte(`{"days":4294967296}`), &req); e == nil {
		t.Fatal("u32 overflow")
	}
	var totals TokenTotals
	for _, raw := range []string{`{}`, `{"input_tokens":null,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0,"total_tokens":0,"cost_usd":0}`} {
		if e := json.Unmarshal([]byte(raw), &totals); e == nil {
			t.Fatal("accepted missing/null fields", raw)
		}
	}
	raw := []byte(`{"input_tokens":18446744073709551615,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0,"total_tokens":18446744073709551615,"cost_usd":1000000000000000.1}`)
	if e := json.Unmarshal(raw, &totals); e != nil || totals.InputTokens != math.MaxUint64 || math.Float64bits(totals.CostUSD) != 0x430c6bf526340000 {
		t.Fatal(totals, e)
	}
	encoded, e := json.Marshal(CcusageCheck{})
	if e != nil || !strings.Contains(string(encoded), `"rows":[]`) || !strings.Contains(string(encoded), `"daily":[]`) || !strings.Contains(string(encoded), `"error":null`) {
		t.Fatal(string(encoded), e)
	}
	encoded, e = json.Marshal(TokenTotals{CostUSD: math.NaN()})
	if e != nil || !strings.Contains(string(encoded), `"cost_usd":null`) {
		t.Fatal(string(encoded), e)
	}
}

func TestDTOFloatSerializationUsesPinnedSerdeZmijBoundaries(t *testing.T) {
	for _, test := range []struct {
		value float64
		text  string
	}{{1e-6, "1e-6"}, {1e-5, "0.00001"}, {1e15, "1000000000000000.0"}, {1e16, "1e+16"}, {math.Copysign(0, -1), "-0.0"}} {
		raw, e := json.Marshal(TokenTotals{CostUSD: test.value})
		if e != nil || !strings.HasSuffix(string(raw), `"cost_usd":`+test.text+`}`) {
			t.Fatal(test, string(raw), e)
		}
	}
}

func privateExe(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "npx")
	if e := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	return p
}

func TestFindNPXPreservesSourceFileNotExecutableAndPathOrder(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	a, b := filepath.Join(first, "npx"), filepath.Join(second, "npx")
	if e := os.WriteFile(a, []byte("not executable"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(b, []byte("x"), 0700); e != nil {
		t.Fatal(e)
	}
	if got := findNPX([]string{first, second}); got != a {
		t.Fatal(got)
	}
	if e := os.Remove(a); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(a, 0700); e != nil {
		t.Fatal(e)
	}
	if got := findNPX([]string{first, second}); got != b {
		t.Fatal(got)
	}
}

func TestSourceDiscoveryPreservesSymlinkParentTraversal(t *testing.T) {
	root := t.TempDir()
	actual := filepath.Join(root, "real", "child")
	if e := os.MkdirAll(actual, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(actual, filepath.Join(root, "alias")); e != nil {
		t.Fatal(e)
	}
	expectedParent := filepath.Join(root, "alias") + "/.."
	if e := os.WriteFile(filepath.Join(root, "real", "npx"), []byte("#!/bin/sh\ncase \"$PATH\" in \""+expectedParent+"\":*) printf '{}';; *) exit 8;; esac\n"), 0700); e != nil {
		t.Fatal(e)
	}
	// The lexical parent is deliberately absent. Rust PathBuf::join retains
	// the path and lets the filesystem traverse the symlink before '..'.
	got := findNPX([]string{expectedParent})
	if got != expectedParent+"/npx" {
		t.Fatal("source path was lexically cleaned", got)
	}
	if raw, e := Run(context.Background(), got, nil); e != nil || string(raw) != "{}" {
		t.Fatal(string(raw), e)
	}
}

func TestRunPrivateExecutableArgsPATHAndStdin(t *testing.T) {
	exe := privateExe(t, `if read line; then exit 9; fi
case "$PATH" in "$(dirname "$0")":*) ;; *) exit 8;; esac
test "$1" = '--yes' || exit 7
printf '%s' '{"daily":[]}'`)
	raw, e := Run(context.Background(), exe, Args("2026-10-02", "2026-10-03"))
	if e != nil || string(raw) != `{"daily":[]}` {
		t.Fatal(string(raw), e)
	}
}

func TestRunFailureTailJSONAndCancellationJoined(t *testing.T) {
	exe := privateExe(t, "printf 'one\\ntwo\\nthree\\nfour\\nfive\\nsix\\nseven\\n' >&2\nexit 7")
	_, e := Run(context.Background(), exe, nil)
	if e == nil || e.Error() != "ccusage exited with exit status: 7: seven | six | five | four | three" {
		t.Fatal(e)
	}
	exe = privateExe(t, `printf 'not json'`)
	if _, e = Run(context.Background(), exe, nil); e == nil || !strings.HasPrefix(e.Error(), "ccusage output is not JSON: ") {
		t.Fatal(e)
	}
	if _, e = Run(context.Background(), filepath.Join(t.TempDir(), "missing"), nil); e == nil || !strings.HasPrefix(e.Error(), "could not run npx: ") {
		t.Fatal(e)
	}
	exe = privateExe(t, "exec /bin/sleep 30")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, e = Run(ctx, exe, nil); !errors.Is(e, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatal("cancellation did not join", e, time.Since(start))
	}
	if _, e = run(context.Background(), exe, nil, 20*time.Millisecond); e == nil || e.Error() != "ccusage timed out after 0s" {
		t.Fatal(e)
	}
}

func TestRunSourceLossyTailAndInheritedPipesCancellation(t *testing.T) {
	exe := privateExe(t, "printf '\\377\\376\\342\\202\\r\\n' >&2\nexit 2")
	if _, e := Run(context.Background(), exe, nil); e == nil || e.Error() != "ccusage exited with exit status: 2: ���" {
		t.Fatal(e)
	}
	// The direct shell exits while its owned child holds both output pipes.
	// Cancellation must terminate that group and join capture as well as Wait.
	exe = privateExe(t, "/bin/sleep 30 &\nexit 0")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, e := Run(ctx, exe, nil); !errors.Is(e, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatal("inherited pipe goroutines outlived cancellation", e, time.Since(start))
	}
}

func TestRunSourceSignalStatusNames(t *testing.T) {
	exe := privateExe(t, "kill -USR1 $$")
	if _, e := Run(context.Background(), exe, nil); e == nil || !strings.Contains(e.Error(), "(SIGUSR1): ") {
		t.Fatal(e)
	}
}
