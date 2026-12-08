package product

import (
	"embed"
	"io"
	"os"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/skills"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// These four templates are the exact pinned Rust format string bodies, with
// Rust line continuations and doubled format braces decoded, not rewritten.
//
//go:embed mockup_prompts/*.txt
var mockupPrompts embed.FS
var mockupSlots agentrun.AssistSlots

func claimMockup(id string) (*agentrun.AssistClaim, error) {
	c := mockupSlots.Claim(id)
	if c == nil {
		return nil, core.Error{Kind: core.Conflict, Detail: "a mockup turn is already running"}
	}
	return c, nil
}
func mockupPrompt(request string, format DesignFormat, file, current, story string) string {
	b, _ := mockupPrompts.ReadFile("mockup_prompts/" + format.String() + ".txt")
	skill := ""
	name := ""
	if format == DesignExcalidraw {
		name = "otto-design-2d"
	}
	if format == DesignScene3D {
		name = "otto-design-3d"
	}
	if name != "" {
		if body, ok := skills.BundledBody(name); ok && strings.TrimSpace(body) != "" {
			skill = "SKILL `" + name + "` — follow it:\n" + strings.TrimSpace(body) + "\n\n"
		}
	}
	return strings.NewReplacer("{user_prompt}", request, "{file}", file, "{current}", current, "{story}", story, "{skill}", skill).Replace(string(b))
}
func writeMockupSource(path string, b []byte) error {
	tmp := strings.TrimSuffix(path, filepath.Ext(path)) + "." + core.NewID() + ".tmp"
	if e := os.WriteFile(tmp, b, 0666); e != nil {
		_ = os.Remove(tmp)
		return mediaIOError("write mockup source", e)
	}
	if e := os.Rename(tmp, path); e != nil {
		_ = os.Remove(tmp)
		return mediaIOError("write mockup source", e)
	}
	return nil
}
func readMockupText(path string) (string, bool) {
	f, e := os.Open(path)
	if e != nil {
		return "", false
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, AttachmentMaxRawBytes+1))
	if e != nil || len(b) > AttachmentMaxRawBytes || !utf8.Valid(b) {
		return "", false
	}
	return string(b), true
}
func resolveMockupSource(path, current string, format DesignFormat, reply string) string {
	edited, _ := readMockupText(path)
	if strings.TrimSpace(edited) != "" && strings.TrimSpace(edited) != strings.TrimSpace(current) {
		return edited
	}
	if source, ok := agentrun.ExtractFenced(reply, format.FenceLanguage()); ok {
		_ = os.WriteFile(path, []byte(source), 0666)
		return source
	}
	return current
}
