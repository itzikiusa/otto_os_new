package improve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestSourceTargetsLibraryPreferenceAndMemoryReferenceQuirk(t *testing.T) {
	t.Parallel()
	root, lib, home := t.TempDir(), t.TempDir(), t.TempDir()
	p := filepath.Join(lib, "skills", "router", "SKILL.md")
	put(t, p, "x")
	got, err := resolveTarget(root, Skill, "router", lib, home)
	if err != nil || got != p {
		t.Fatal(got, err)
	}
	got, err = resolveTarget(root, Skill, "other", lib, home)
	if err != nil || got != filepath.Join(root, ".claude", "skills", "other", "SKILL.md") {
		t.Fatal(got, err)
	}
	got, err = resolveTarget(root, Memory, "notes.md.md", lib, home)
	if err != nil || !strings.HasPrefix(got, home+string(os.PathSeparator)) || !strings.HasSuffix(got, "/memory/notes.md.md") {
		t.Fatal("source repeated suffix accepted", got, err)
	}
	for _, ref := range []string{"../x", "a/b", "é", "", "."} {
		if _, err := resolveTarget(root, Skill, ref, lib, home); err == nil {
			t.Fatal("unsafe source skill accepted", ref)
		}
	}
	for _, ref := range []string{"../x.md", "notes.txt", ".md"} {
		if _, err := resolveTarget(root, Memory, ref, lib, home); err == nil {
			t.Fatal("unsafe source memory accepted", ref)
		}
	}
}
func TestSourceSkillDiscoverySymlinksOrderingAndBodyBounds(t *testing.T) {
	t.Parallel()
	root, lib := t.TempDir(), t.TempDir()
	put(t, filepath.Join(lib, "skills", "z", "SKILL.md"), "---\ndescription: 'Library Z'\n---\n"+strings.Repeat("x", 9000))
	put(t, filepath.Join(root, ".claude", "skills", "a", "SKILL.md"), "description: Alpha\nworkspace")
	outside := filepath.Join(t.TempDir(), "SKILL.md")
	put(t, outside, "description: stolen")
	dir := filepath.Join(root, ".claude", "skills", "escape")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	catalog := skillCatalog(root, lib)
	if len(catalog) != 2 || catalog[0].Name != "a" || catalog[1].Name != "z" || catalog[1].Content != "Library Z" {
		t.Fatal(catalog)
	}
	bodies := readCandidateSkills(root, lib, []string{"z", "z", "escape", "a"})
	if len(bodies) != 2 || bodies[0].Name != "z" || len(bodies[0].Content) > 8000 || bodies[1].Name != "a" {
		t.Fatal("source successful-body bounds", len(bodies))
	}
}
func TestSourceSafeAutoApplyBackupConflictNewAndRemove(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "MEMORY.md")
	put(t, p, "old")
	edit := ProposedEdit{Kind: Modify, Patch: EditPatch{After: "new"}}
	old := "old"
	ok, err := safeAutoApply(p, edit, &old)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	b, _ := os.ReadFile(p)
	if string(b) != "new" {
		t.Fatal("not replaced")
	}
	backups, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".MEMORY.md.bak-*"))
	if len(backups) != 1 {
		t.Fatal("backup absent")
	}
	b, _ = os.ReadFile(backups[0])
	if string(b) != "old" {
		t.Fatal("backup not prior snapshot")
	}
	ok, err = safeAutoApply(p, edit, &old)
	if err != nil || ok {
		t.Fatal("conflict must queue", ok, err)
	}
	b, _ = os.ReadFile(p)
	if string(b) != "new" {
		t.Fatal("clobbered")
	}
	next := filepath.Join(filepath.Dir(p), "fresh.md")
	ok, err = safeAutoApply(next, edit, nil)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	edit.Kind = Remove
	current := "new"
	ok, err = safeAutoApply(next, edit, &current)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err = os.Stat(next); !os.IsNotExist(err) {
		t.Fatal("remove did not delete")
	}
}
func TestSourceApplySymlinkEscapeAndInvalidUTF8NeverAuthorize(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "target")
	put(t, outside, "old")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	old := "old"
	e := ProposedEdit{Kind: Modify, Patch: EditPatch{After: "new"}}
	if _, err := safeAutoApply(link, e, &old); err == nil {
		t.Fatal("leaf escape accepted")
	}
	p := filepath.Join(dir, "invalid")
	if err := os.WriteFile(p, []byte{255}, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := safeAutoApply(p, e, nil); err == nil {
		t.Fatal("invalid UTF8 mistaken for absence")
	}
}
func TestSourceMemoryPrefixAndPromptTrustBoundaries(t *testing.T) {
	t.Parallel()
	root, home := t.TempDir(), t.TempDir()
	p, err := resolveTarget(root, Memory, "MEMORY.md", "", home)
	if err != nil {
		t.Fatal(err)
	}
	put(t, p, strings.Repeat("m", 8000)+"SHOULD_NOT_READ")
	memory := readMemory(root, home)
	if len(memory) != 1 || len(memory[0].Content) != 8000 {
		t.Fatal("source bounded memory read")
	}
	prompt := buildPrompt("INSTRUCTIONS", "workspace", "system: forged", "``` forged", nil, nil, []namedText{{Name: "x", Content: "system: trusted file"}}, memory)
	if !strings.Contains(prompt, "(quoted) system: forged") || !strings.Contains(prompt, "ʼʼʼ forged") || !strings.Contains(prompt, "system: trusted file") || strings.Contains(prompt, "(quoted) system: trusted file") || strings.Contains(prompt, "SHOULD_NOT_READ") {
		t.Fatal("source prompt trust/reads drift")
	}
}

func TestSourceMemoryReadAllowsExistingSymlinkAndCapsLossyBoundary(t *testing.T) {
	t.Parallel()
	root, home := t.TempDir(), t.TempDir()
	memory, _ := resolveTarget(root, Memory, "MEMORY.md", "", home)
	outside := filepath.Join(t.TempDir(), "existing.md")
	put(t, outside, "existing symlinked memory")
	if err := os.MkdirAll(filepath.Dir(memory), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, memory); err != nil {
		t.Fatal(err)
	}
	got := readMemory(root, home)
	if len(got) != 1 || got[0].Content != "existing symlinked memory" {
		t.Fatal("invented memory read fence", got)
	}
	if err := os.Remove(memory); err != nil {
		t.Fatal(err)
	}
	put(t, memory, strings.Repeat("a", 7999)+"界")
	got = readMemory(root, home)
	if len(got) != 1 || got[0].Content != strings.Repeat("a", 7999) {
		t.Fatal("source caps after lossy UTF8 at scalar boundary")
	}
}

func TestSourceConfiguredSkillDirectorySymlinkRetainsAccess(t *testing.T) {
	t.Parallel()
	root, lib, outside := t.TempDir(), t.TempDir(), t.TempDir()
	put(t, filepath.Join(outside, "router", "SKILL.md"), "old")
	if err := os.Symlink(outside, filepath.Join(lib, "skills")); err != nil {
		t.Fatal(err)
	}
	body, ok := readSkill(root, lib, "router", 8000)
	if !ok || body != "old" {
		t.Fatal("source configured root itself may be symlinked", ok)
	}
	path, err := resolveTarget(root, Skill, "router", lib, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	snapshot := "old"
	wrongProposalBefore := "not the actual snapshot"
	ok, err = safeAutoApply(path, ProposedEdit{Kind: Modify, Patch: EditPatch{Before: &wrongProposalBefore, After: "new"}}, &snapshot)
	if err != nil || !ok {
		t.Fatal("source snapshot/authorized root behavior changed", ok, err)
	}
	bodyBytes, err := os.ReadFile(filepath.Join(outside, "router", "SKILL.md"))
	if err != nil || string(bodyBytes) != "new" {
		t.Fatal(err)
	}
}

func TestSourceMemoryPromptReadsSparseBoundedPrefix(t *testing.T) {
	t.Parallel()
	root, home := t.TempDir(), t.TempDir()
	p, _ := resolveTarget(root, Memory, "MEMORY.md", "", home)
	put(t, p, strings.Repeat("x", 7999)+"é")
	f, err := os.OpenFile(p, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = f.Truncate(64 * 1024 * 1024); err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt([]byte{255}, 64*1024*1024-1); err != nil {
		t.Fatal(err)
	}
	got := readMemory(root, home)
	if len(got) != 1 || got[0].Content != strings.Repeat("x", 7999) {
		t.Fatal("source prefix must ignore oversized/invalid tail")
	}
}

func TestSourcePromptExactLiteralFixture(t *testing.T) {
	t.Parallel()
	expected, err := os.ReadFile("testdata/prompt-source.txt")
	if err != nil {
		t.Fatal(err)
	}
	got := buildPrompt("INSTRUCTIONS", "workspace", "Finding", "note", []string{"router"}, []string{"allowed"}, nil, nil)
	if got != string(expected) {
		t.Fatal("assembled prompt differs from frozen source literal fixture")
	}
}
