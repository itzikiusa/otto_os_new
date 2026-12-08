package e2eprotocol

import (
	"fmt"
	"os"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
)

// WriteVaultArtifacts mirrors the source's isolated session-turn file protocol.
// Only the server instruction prefix can nominate a bounded temporary artifact.
func WriteVaultArtifacts(prompt string, done *string, tempRoot string) error {
	first, _, _ := strings.Cut(prompt, "\n")
	if strings.Contains(prompt, "\n") {
		first = strings.TrimSuffix(first, "\r")
	}
	contract, contents := "", ""
	switch first {
	case "OTTO_TASK: vault_docs_write", "OTTO_TASK: vault_docs_summarize":
		contract = "FINALLY, write a results file to this exact filesystem path: `"
		contents = `{"written":[]}`
	case "OTTO_TASK: vault_docs_revise":
		contract = "FINALLY, write ONLY this JSON shape to `"
		contents = `{"written":[]}`
	case "OTTO_TASK: vault_docs_review":
		contract = "OUTPUT — write ONLY one JSON array to `"
		contents = "[]"
	case "OTTO_TASK: vault_docs_refine":
	default:
		return nil
	}
	instructions := prompt
	for _, boundary := range []string{"\nRequest:", "\nORIGINAL REQUEST:", "\nRequest the writers documented:"} {
		if at := strings.Index(instructions, boundary); at >= 0 {
			instructions = instructions[:at]
		}
	}
	publish := func(path, contents string) error {
		parent := transcript.ParentPath(path)
		name := filepath.Base(path)
		if parent == nil || !transcript.PathEqual(*parent, tempRoot) || !strings.HasPrefix(name, "otto-vaultdocs-") || !strings.HasSuffix(name, ".json") {
			return fmt.Errorf("offline Vault result path is not a server-owned temporary artifact")
		}
		temporary := strings.TrimSuffix(path, ".json") + ".e2e.tmp"
		if e := os.WriteFile(temporary, []byte(contents), 0666); e != nil {
			return e
		}
		return os.Rename(temporary, path)
	}
	if contract != "" {
		if at := strings.Index(instructions, contract); at >= 0 {
			path, _, _ := strings.Cut(instructions[at+len(contract):], "`")
			if e := publish(path, contents); e != nil {
				return e
			}
		}
	}
	if done != nil {
		return publish(*done, `{"status":"done","summary":"Offline fixture completed; no notes written."}`)
	}
	return nil
}
