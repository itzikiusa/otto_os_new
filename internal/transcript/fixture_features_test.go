package transcript

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestCopiedFixturesKeepSourceFeatureAssertions(t *testing.T) {
	cases := []struct {
		dir, name string
		provider  Provider
		check     func(Folded) bool
	}{
		{"claude", "01-basic-tools", ProviderClaude, func(f Folded) bool {
			return hasBlock(f, func(b Block) bool { return b.Name == "Edit" && b.Tool == ToolEdit && b.Result != nil }) && hasBlock(f, func(b Block) bool { return b.Tool == ToolShell }) && f.Stats.InputTokens != nil
		}},
		{"claude", "02-image-paste", ProviderClaude, func(f Folded) bool {
			return hasBlock(f, func(b Block) bool { return b.Kind == "image" }) && hasArtifact(f, ArtifactImage)
		}},
		{"claude", "04-task-create-update", ProviderClaude, func(f Folded) bool {
			return hasBlock(f, func(b Block) bool { return b.Kind == "tasks" && len(b.Tasks) > 0 })
		}},
		{"claude", "06-queue-operation", ProviderClaude, func(f Folded) bool { return hasBlock(f, func(b Block) bool { return b.Kind == "queued" }) }},
		{"claude", "07-pr-link", ProviderClaude, func(f Folded) bool {
			return hasArtifact(f, ArtifactPR) && hasBlock(f, func(b Block) bool { return b.Kind == "artifact" })
		}},
		{"claude", "08-mcp-toolsearch", ProviderClaude, func(f Folded) bool {
			return hasBlock(f, func(b Block) bool { return b.Tool == ToolMCP }) && hasBlock(f, func(b Block) bool { return b.Name == "ToolSearch" && b.Result != nil })
		}},
		{"claude", "09-bare-string-result", ProviderClaude, func(f Folded) bool { return hasBlock(f, func(b Block) bool { return b.Result != nil && !b.Result.OK }) }},
		{"claude", "10-write-structured-patch", ProviderClaude, func(f Folded) bool {
			return hasArtifact(f, ArtifactFile) && hasBlock(f, func(b Block) bool { return b.Result != nil && b.Result.Patch != nil && b.Result.FilePath != nil })
		}},
		{"claude", "11-cost-state", ProviderClaude, func(f Folded) bool { return f.Stats.CostUSD != nil || f.Stats.InputTokens != nil }},
		{"claude", "13-system-reminder-in-tool-result", ProviderClaude, func(f Folded) bool {
			return hasBlock(f, func(b Block) bool {
				return b.Result != nil && b.Result.Text != nil && strings.Contains(*b.Result.Text, "<system-reminder>")
			})
		}},
		{"claude", "14-stop-hook", ProviderClaude, func(f Folded) bool { return hasNote(f, NoteHook) }},
		{"claude", "15-overflow", ProviderClaude, func(f Folded) bool {
			return f.Stats.DurationMS != nil && *f.Stats.DurationMS == ^uint64(0) && f.Stats.OutputTokens != nil && *f.Stats.OutputTokens == ^uint64(0) && f.Stats.InputTokens != nil && *f.Stats.InputTokens == 0
		}},
		{"codex-new", "01-command-agent-message", ProviderCodex, func(f Folded) bool {
			return hasBlock(f, func(b Block) bool { return b.Tool == ToolShell && b.Result != nil }) && hasBlock(f, func(b Block) bool { return b.Kind == "text" }) && f.Stats.ReasoningSteps > 0
		}},
		{"codex-new", "02-file-change-token-usage", ProviderCodex, func(f Folded) bool {
			return f.Stats.InputTokens != nil && len(f.Artifacts) > 0 && hasBlock(f, func(b Block) bool {
				return (b.Tool == ToolEdit || b.Tool == ToolWrite) && b.Result != nil && b.Result.Patch != nil
			})
		}},
		{"codex-new", "03-mcp-tool-call", ProviderCodex, func(f Folded) bool { return hasBlock(f, func(b Block) bool { return b.Tool == ToolMCP }) }},
		{"codex-new", "04-context-compaction", ProviderCodex, func(f Folded) bool { return hasNote(f, NoteCompaction) }},
		{"codex-new", "05-extension-imageview", ProviderCodex, func(f Folded) bool {
			return hasBlock(f, func(b Block) bool { return b.Tool == ToolWeb || b.Tool == ToolRead || b.Tool == ToolOther })
		}},
		{"codex-old", "07-exec-command", ProviderCodex, func(f Folded) bool {
			return hasBlock(f, func(b Block) bool { return b.Name == "exec_command" && b.Tool == ToolShell && b.Result != nil })
		}},
		{"codex-old", "08-custom-exec-patch", ProviderCodex, func(f Folded) bool {
			return hasBlock(f, func(b Block) bool {
				return (b.Tool == ToolEdit || b.Tool == ToolWrite) && b.Result != nil && b.Result.Patch != nil
			}) && hasBlock(f, func(b Block) bool { return b.Name == "exec_command" || b.Name == "exec" })
		}},
		{"codex-old", "09-mcp-end", ProviderCodex, func(f Folded) bool { return hasBlock(f, func(b Block) bool { return b.Tool == ToolMCP }) }},
		{"codex-old", "10-web-search", ProviderCodex, func(f Folded) bool { return hasBlock(f, func(b Block) bool { return b.Tool == ToolWeb }) }},
		{"codex-old", "11-compacted", ProviderCodex, func(f Folded) bool { return hasNote(f, NoteCompaction) }},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join("testdata/fixtures", tt.dir, tt.name+".jsonl")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			f := FoldBytes(tt.provider, raw, FoldOpts{})
			if !tt.check(f) {
				t.Fatal("source fixture assertion not preserved")
			}
		})
	}
}
func hasBlock(f Folded, predicate func(Block) bool) bool {
	for _, turn := range f.Turns {
		for _, block := range turn.Turn.Blocks {
			if predicate(block) {
				return true
			}
		}
	}
	return false
}
func hasArtifact(f Folded, kind ArtifactKind) bool {
	for _, artifact := range f.Artifacts {
		if artifact.Kind == kind {
			return true
		}
	}
	return false
}
func hasNote(f Folded, kind SystemNoteKind) bool {
	for _, turn := range f.Turns {
		for _, note := range turn.Turn.System {
			if note.Kind == kind {
				return true
			}
		}
	}
	return false
}

func TestAllCopiedMainAndSubagentFixturesPageWithoutLostTurns(t *testing.T) {
	count := 0
	err := filepath.WalkDir("testdata/fixtures", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		provider := ProviderClaude
		if strings.Contains(path, "codex-") {
			provider = ProviderCodex
		}
		f := FoldBytes(provider, raw, FoldOpts{})
		if f.RecordCount == 0 || len(f.Turns) == 0 || f.Stats.UnknownRecords != 0 {
			t.Fatal(path, f.Stats)
		}
		var before *uint64
		total := 0
		for {
			page := f.Page(before, 2, nil)
			total += len(page.Turns)
			if !page.HasEarlier {
				break
			}
			cursor, err := strconv.ParseUint(page.Cursor, 10, 64)
			if err != nil || before != nil && cursor >= *before || total > len(f.Turns) {
				t.Fatal(path, page.Cursor, err)
			}
			before = &cursor
		}
		if total != len(f.Turns) {
			t.Fatal(path, total, len(f.Turns))
		}
		count++
		return nil
	})
	if err != nil || count != 27 {
		t.Fatal(count, err)
	}
}
