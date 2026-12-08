package product

import (
	"errors"
	"os"
	"otto/internal/agentrun"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"testing"
)

func TestMockupSourceHTMLPromptHasSentinelFileAndRules(t *testing.T) {
	p := mockupPrompt("a settings page", DesignHTML, "design.html", "<html></html>", "My Story")
	for _, v := range []string{"OTTO_TASK: mockup_assist", "design.html", "SELF-CONTAINED HTML", "My Story", "a settings page"} {
		if !strings.Contains(p, v) {
			t.Fatal(v)
		}
	}
}
func TestMockupSourceMermaidPromptPointsAtMMDFile(t *testing.T) {
	p := mockupPrompt("a login flow", DesignMermaid, "design.mmd", "flowchart TD\n", "S")
	for _, v := range []string{"OTTO_TASK: mockup_assist", "design.mmd", "sequenceDiagram"} {
		if !strings.Contains(p, v) {
			t.Fatal(v)
		}
	}
	if strings.Contains(p, "SELF-CONTAINED HTML") {
		t.Fatal(p)
	}
}
func TestMockupSourceExcalidrawAndScene3DPromptsCarryTheirSchemas(t *testing.T) {
	p := mockupPrompt("a checkout flow", DesignExcalidraw, "design.excalidraw", "{}", "S")
	for _, v := range []string{"OTTO_TASK: mockup_assist", "design.excalidraw", "\"type\":\"excalidraw\"", "frame"} {
		if !strings.Contains(p, v) {
			t.Fatal(v)
		}
	}
	p = mockupPrompt("a kiosk", DesignScene3D, "scene.json", "{}", "S")
	for _, v := range []string{"scene.json", "otto-scene3d", "DEGREES", "attachment_id"} {
		if !strings.Contains(p, v) {
			t.Fatal(v)
		}
	}
}
func TestMockupSourceUnknownFormatIsRejectedNotDefaulted(t *testing.T) {
	bad := "weird"
	if _, e := ParseDesignOrDefault(&bad, DesignHTML); e == nil {
		t.Fatal("accepted")
	} else {
		var domain core.Error
		if !errors.As(e, &domain) || domain.Kind != core.Invalid {
			t.Fatal("source Error::Invalid predicate", e)
		}
	}
	if f, e := ParseDesignOrDefault(nil, DesignHTML); e != nil || f != DesignHTML {
		t.Fatal(f, e)
	}
	if DesignMermaid.FileName() != "design.mmd" || DesignHTML.FileName() != "design.html" || DesignMermaid.MIME() != "text/vnd.mermaid" || DesignHTML.MIME() != "text/html" {
		t.Fatal("registry")
	}
	if !strings.Contains(DesignHTML.BaseStub("T"), "<!doctype html>") || !strings.Contains(DesignMermaid.BaseStub("T"), "flowchart") {
		t.Fatal("stub")
	}
}
func TestMockupSourceExtractFencedHTMLAndMermaid(t *testing.T) {
	for _, q := range [][3]string{{"Built it.\n\n```html\n<!doctype html><body>hi</body>\n```", "html", "<!doctype html><body>hi</body>"}, {"Done.\n\n```mermaid\nflowchart TD\n  A-->B\n```", "mermaid", "flowchart TD\n  A-->B"}, {"```json\n{\"type\":\"otto-scene3d\"}\n```", DesignScene3D.FenceLanguage(), "{\"type\":\"otto-scene3d\"}"}} {
		v, ok := agentrun.ExtractFenced(q[0], q[1])
		if !ok || v != q[2] {
			t.Fatal(v, ok)
		}
	}
	if _, ok := agentrun.ExtractFenced("no fence", "html"); ok {
		t.Fatal("fence")
	}
}
func TestMockupSourceOwnershipRejectsOverlapAndReleasesAfterFailure(t *testing.T) {
	key := t.Name()
	c, e := claimMockup(key)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = claimMockup(key); e == nil {
		t.Fatal("overlap")
	}
	c.Close()
	c, e = claimMockup(key)
	if e != nil {
		t.Fatal(e)
	}
	c.Close()
}
func TestMockupSourceFailedStorageWriteCannotReportSuccess(t *testing.T) {
	d := t.TempDir()
	if e := writeMockupSource(filepath.Join(d, "absent/file"), []byte("new source")); e == nil {
		t.Fatal("success")
	}
	p := filepath.Join(d, "source")
	if e := writeMockupSource(p, []byte("stored")); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(p)
	if e != nil || string(b) != "stored" {
		t.Fatal(string(b), e)
	}
}
func TestMockupSourceCappedReadRefusesNonUTF8AndMissing(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "small.html")
	os.WriteFile(p, []byte("<p>ok</p>"), 0600)
	if v, ok := readMockupText(p); !ok || v != "<p>ok</p>" {
		t.Fatal(v, ok)
	}
	p = filepath.Join(d, "bin.html")
	os.WriteFile(p, []byte{255, 254, 0}, 0600)
	if _, ok := readMockupText(p); ok {
		t.Fatal("utf8")
	}
	if _, ok := readMockupText(filepath.Join(d, "missing")); ok {
		t.Fatal("missing")
	}
}
func TestMockupSourceResolvePrefersEditedFileThenReply(t *testing.T) {
	p := filepath.Join(t.TempDir(), "design.html")
	os.WriteFile(p, []byte("<html>edited</html>"), 0600)
	if got := resolveMockupSource(p, "<html>stub</html>", DesignHTML, ""); !strings.Contains(got, "edited") {
		t.Fatal(got)
	}
	os.WriteFile(p, []byte("<html>stub</html>"), 0600)
	if got := resolveMockupSource(p, "<html>stub</html>", DesignHTML, "Here.\n\n```html\n<html>from-reply</html>\n```"); !strings.Contains(got, "from-reply") {
		t.Fatal(got)
	}
	b, e := os.ReadFile(p)
	if e != nil || !strings.Contains(string(b), "from-reply") {
		t.Fatal(string(b), e)
	}
}
