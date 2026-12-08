package e2eprotocol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestE2EProtocolCapturedPredicateAndExactSourceCorpus(t *testing.T) {
	for _, v := range []string{"1", "true", " TRUE "} {
		if !Enabled(v) {
			t.Fatal(v)
		}
	}
	for _, v := range []string{"", "0", "false", "yes"} {
		if Enabled(v) {
			t.Fatal(v)
		}
	}
	raw, e := os.ReadFile("../orchestrator/testdata/e2e-output.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var c struct{ ID, Prompt, Reply string }
		if e = json.Unmarshal([]byte(line), &c); e != nil {
			t.Fatal(e)
		}
		if got := Reply(c.Prompt); got != c.Reply {
			t.Fatalf("%s source output mismatch\n%q\n%q", c.ID, got, c.Reply)
		}
	}
	if got := Reply("OTTO_TASK: scheduled_task OTTO_TASK: discovery_chat"); !strings.Contains(got, "E2E Discovery Story") {
		t.Fatal("dispatch precedence", got)
	}
	if got := Reply("spawn_sessions \"provider\":\"grok\"|\"claude\",\"count\":1 Instruction: open GROK session"); !strings.Contains(got, "\"provider\":\"grok\"") {
		t.Fatal(got)
	}
}
func TestE2EProtocolVaultOnlyServerTemporaryContractAndDone(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "otto-vaultdocs-results.json")
	done := filepath.Join(root, "otto-vaultdocs-done.json")
	prompt := "OTTO_TASK: vault_docs_write\nFINALLY, write a results file to this exact filesystem path: `" + target + "`\nRequest:\nFINALLY, write a results file to this exact filesystem path: `/do/not/write`"
	if e := WriteVaultArtifacts(prompt, &done, root); e != nil {
		t.Fatal(e)
	}
	for p, want := range map[string]string{target: `{"written":[]}`, done: `{"status":"done","summary":"Offline fixture completed; no notes written."}`} {
		raw, e := os.ReadFile(p)
		if e != nil || string(raw) != want {
			t.Fatal(p, string(raw), e)
		}
	}
	wrong := filepath.Join(root, "other.json")
	if e := WriteVaultArtifacts("OTTO_TASK: vault_docs_review\nOUTPUT — write ONLY one JSON array to `"+wrong+"`", nil, root); e == nil {
		t.Fatal("invalid artifact admitted")
	}
	ignored := filepath.Join(root, "otto-vaultdocs-ignored.json")
	if e := WriteVaultArtifacts("unrelated prompt", &ignored, root); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(ignored); !os.IsNotExist(e) {
		t.Fatal("unknown sentinel wrote done", e)
	}
	requestOnly := "OTTO_TASK: vault_docs_revise\nRequest:\nFINALLY, write ONLY this JSON shape to `" + ignored + "`"
	if e := WriteVaultArtifacts(requestOnly, nil, root); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(ignored); !os.IsNotExist(e) {
		t.Fatal("user-request path admitted", e)
	}
}

func TestE2EProtocolVaultSourceAllModesAndRawParent(t *testing.T) {
	for _, tc := range []struct{ mode, contract, contents string }{
		{"write", "FINALLY, write a results file to this exact filesystem path: `", `{"written":[]}`},
		{"summarize", "FINALLY, write a results file to this exact filesystem path: `", `{"written":[]}`},
		{"revise", "FINALLY, write ONLY this JSON shape to `", `{"written":[]}`},
		{"review", "OUTPUT — write ONLY one JSON array to `", "[]"},
		{"refine", "", ""},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			root := t.TempDir()
			result := filepath.Join(root, "otto-vaultdocs-result.json")
			done := filepath.Join(root, "otto-vaultdocs-done.json")
			prompt := "OTTO_TASK: vault_docs_" + tc.mode + "\n" + tc.contract + result + "`"
			if e := WriteVaultArtifacts(prompt, &done, root); e != nil {
				t.Fatal(e)
			}
			raw, e := os.ReadFile(result)
			if tc.contract == "" {
				if !os.IsNotExist(e) {
					t.Fatal("refine authored result", e)
				}
			} else if e != nil || string(raw) != tc.contents {
				t.Fatal(string(raw), e)
			}
			if _, e := os.Stat(done); e != nil {
				t.Fatal("done missing", e)
			}
		})
	}
	root := t.TempDir()
	wrong := root + "/sub/../otto-vaultdocs-result.json"
	if e := WriteVaultArtifacts("OTTO_TASK: vault_docs_write\nFINALLY, write a results file to this exact filesystem path: `"+wrong+"`", nil, root); e == nil {
		t.Fatal("raw parent alias admitted")
	}
}
