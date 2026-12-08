//go:build (darwin || linux) && cgo

package orchestrator

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sourceE2ETurn(t *testing.T, prompt string) string {
	t.Helper()
	r, _, cwd := privateRunner(t, "source-e2e")
	corpus, e := filepath.Abs("testdata/e2e-output.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	r.options.Env = append(r.options.Env, [2]string{"OTTO_ORCH_E2E_CORPUS", corpus})
	reply, e := r.RunPrompt(context.Background(), prompt, cwd, nil, time.Second)
	if e != nil {
		t.Fatal(e)
	}
	return reply
}
func TestSourceCaseRoutesBySentinel(t *testing.T) {
	sourceAssert(t, "e2e_stub.rs:312", strings.Contains(sourceE2ETurn(t, "foo OTTO_TASK: discovery_chat bar"), `"actions"`))
	sourceAssert(t, "e2e_stub.rs:314", strings.Contains(sourceE2ETurn(t, "x OTTO_TASK: canvas_assist y"), "```mermaid"))
	mh := sourceE2ETurn(t, "OTTO_TASK: mockup_assist edit `mockup.html`")
	sourceAssert(t, "e2e_stub.rs:317", strings.Contains(mh, "```html") && strings.Contains(mh, "E2E mockup"))
	sourceAssert(t, "e2e_stub.rs:319", strings.Contains(sourceE2ETurn(t, "OTTO_TASK: mockup_assist edit `mockup.mmd`"), "```mermaid"))
	db := sourceE2ETurn(t, "OTTO_TASK: db_assist read SCHEMA.md")
	sourceAssert(t, "e2e_stub.rs:322", strings.Contains(db, "```sql") && strings.Contains(strings.ToUpper(db), "SELECT"))
	st := sourceE2ETurn(t, "OTTO_TASK: scheduled_task run the job")
	sourceAssert(t, "e2e_stub.rs:325", strings.Contains(st, "Reviewed:") && strings.Contains(st, "\n---\n"))
	sourceAssert(t, "e2e_stub.rs:326", sourceE2ETurn(t, "no sentinel") == "OK")
}
func TestSourceCaseDesignAssistNamedFile(t *testing.T) {
	h := sourceE2ETurn(t, "OTTO_TASK: design_assist edit `design.html`\n[R1] Hero (site)\n")
	sourceAssert(t, "e2e_stub.rs:332", strings.Contains(h, "```html") && strings.Contains(h, "E2E design") && strings.Contains(h, "[R1]"))
	m := sourceE2ETurn(t, "OTTO_TASK: design_assist edit `source.mmd`")
	sourceAssert(t, "e2e_stub.rs:334", strings.Contains(m, "```mermaid") && !strings.Contains(m, "[R1]"))
	s := sourceE2ETurn(t, "OTTO_TASK: design_assist edit `scene.json`")
	sourceAssert(t, "e2e_stub.rs:336", strings.Contains(s, `"otto-scene3d"`))
	c := sourceE2ETurn(t, "OTTO_TASK: design_assist MODE: critique `design.html`")
	sourceAssert(t, "e2e_stub.rs:338", !strings.Contains(c, "```"))
}
func TestSourceCaseSpawnPlanCustomProvider(t *testing.T) {
	prompt := "schema: {\"action\":\"spawn_sessions\",\"provider\":\"claude\"|\"codex\"|\"grok\",\"count\":<1-255>}\n\nInstruction: open grok session"
	reply := sourceE2ETurn(t, prompt)
	sourceAssert(t, "e2e_stub.rs:347", strings.Contains(reply, `"action":"spawn_sessions"`))
	sourceAssert(t, "e2e_stub.rs:348", strings.Contains(reply, `"provider":"grok"`))
	none := "schema: {\"action\":\"spawn_sessions\",\"provider\":\"claude\"|\"codex\",\"count\":<1-255>}\n\nInstruction: do something vague"
	sourceAssert(t, "e2e_stub.rs:351", sourceE2ETurn(t, none) == "OK")
}
func TestSourceCaseCanvasFormatAware(t *testing.T) {
	ex := sourceE2ETurn(t, "OTTO_TASK: canvas_assist edit `canvas.json` please")
	sourceAssert(t, "e2e_stub.rs:358", strings.Contains(ex, "```json"))
	sourceAssert(t, "e2e_stub.rs:359", strings.Contains(ex, `"type":"excalidraw"`))
	sourceAssert(t, "e2e_stub.rs:360", !strings.Contains(ex, "```mermaid"))
}
func TestSourceCaseCanvasD2(t *testing.T) {
	d := sourceE2ETurn(t, "OTTO_TASK: canvas_assist edit the D2 file `canvas.d2`")
	sourceAssert(t, "e2e_stub.rs:366", strings.Contains(d, "```d2"))
	sourceAssert(t, "e2e_stub.rs:367", !strings.Contains(d, "```mermaid"))
}

func TestPrivateSourceFixtureRejectsUnprovisionedPrompt(t *testing.T) {
	r, root, cwd := privateRunner(t, "source-e2e")
	corpus, e := filepath.Abs("testdata/e2e-output.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	r.options.Env = append(r.options.Env, [2]string{"OTTO_ORCH_E2E_CORPUS", corpus})
	if reply, e := r.RunPrompt(context.Background(), "unprovisioned request must not receive OK", cwd, nil, time.Second); e == nil || reply != "" {
		t.Fatal("fixture fabricated generic success", reply, e)
	}
	if len(attempts(t, root)) != 3 {
		t.Fatal("fixture process failure did not use source retry contract")
	}
}
