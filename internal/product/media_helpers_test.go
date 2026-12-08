package product

import (
	"bytes"
	"encoding/base64"
	"os"
	"otto/internal/designhall"
	"path/filepath"
	"testing"
)

func TestSourceMediaRejectsDisallowedMIME(t *testing.T) {
	if AttachmentAllowedMIME("application/x-sh") {
		t.Fatal("shell")
	}
	if AttachmentAllowedMIME("application/octet-stream") {
		t.Fatal("binary")
	}
	if !AttachmentAllowedMIME("image/png") {
		t.Fatal("PNG")
	}
	if !AttachmentAllowedMIME("application/pdf") {
		t.Fatal("PDF")
	}
	if !AttachmentAllowedMIME("text/markdown") {
		t.Fatal("markdown")
	}
}
func TestSourceMediaSniffDetectsPNGMismatch(t *testing.T) {
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0xd, 0xa, 0x1a, 0xa}
	if !AttachmentSniffOK("image/png", png) {
		t.Fatal("PNG")
	}
	if AttachmentSniffOK("image/png", []byte("not a png")) {
		t.Fatal("mismatch")
	}
}
func TestSourceMediaSniffBinaryAndTextTypes(t *testing.T) {
	if !AttachmentSniffOK("image/jpeg", []byte{0xff, 0xd8, 0xff, 0xe0}) {
		t.Fatal("JPEG")
	}
	if !AttachmentSniffOK("image/gif", []byte("GIF89a....")) {
		t.Fatal("GIF")
	}
	if !AttachmentSniffOK("application/pdf", []byte("%PDF-1.7\n...")) {
		t.Fatal("PDF")
	}
	webp := append([]byte("RIFF"), 0, 0, 0, 0)
	webp = append(webp, []byte("WEBP")...)
	if !AttachmentSniffOK("image/webp", webp) {
		t.Fatal("WEBP")
	}
	if !AttachmentSniffOK("text/html", []byte("<html></html>")) {
		t.Fatal("HTML")
	}
	if !AttachmentSniffOK("image/svg+xml", []byte("<svg/>")) {
		t.Fatal("SVG")
	}
	if AttachmentSniffOK("text/plain", []byte{0xff, 0xfe, 0}) {
		t.Fatal("UTF8")
	}
}
func TestSourceMediaExtensionMatchesMIME(t *testing.T) {
	if AttachmentExtension("image/png") != ".png" {
		t.Fatal("PNG")
	}
	if AttachmentExtension("application/pdf") != ".pdf" {
		t.Fatal("PDF")
	}
	if AttachmentExtension("text/html") != ".html" {
		t.Fatal("HTML")
	}
	if AttachmentExtension("text/markdown") != ".md" {
		t.Fatal("MD")
	}
	if AttachmentExtension("application/vnd.excalidraw+json") != ".excalidraw" {
		t.Fatal("board")
	}
	if AttachmentExtension("application/vnd.otto.scene3d+json") != ".json" {
		t.Fatal("scene")
	}
	if AttachmentExtension("model/gltf-binary") != ".glb" {
		t.Fatal("GLB")
	}
	if AttachmentExtension("model/gltf+json") != ".gltf" {
		t.Fatal("GLTF")
	}
	if AttachmentExtension("application/x-unknown") != ".bin" {
		t.Fatal("unknown")
	}
}
func TestSourceMediaDesignMIMEsAllowedSniffedAndKindDesign(t *testing.T) {
	for _, m := range []string{"application/vnd.excalidraw+json", "application/vnd.otto.scene3d+json", "model/gltf-binary", "model/gltf+json"} {
		if !AttachmentAllowedMIME(m) {
			t.Fatal(m)
		}
		if AttachmentDefaultKind(m) != "design" {
			t.Fatal(m)
		}
	}
	if AttachmentAllowedMIME("text/x-python") {
		t.Fatal("python")
	}
	if AttachmentDefaultKind("image/png") != "image" {
		t.Fatal("image")
	}
	if AttachmentDefaultKind("application/pdf") != "file" {
		t.Fatal("PDF")
	}
	glb := append([]byte("glTF"), 2, 0, 0, 0, 12, 0, 0, 0)
	if !AttachmentSniffOK("model/gltf-binary", glb) {
		t.Fatal("GLB")
	}
	if AttachmentSniffOK("model/gltf-binary", []byte(`{"not":"glb"}`)) {
		t.Fatal("mismatch")
	}
	if !AttachmentSniffOK("application/vnd.excalidraw+json", []byte(" \n{\"type\":\"excalidraw\"}")) {
		t.Fatal("object")
	}
	if !AttachmentSniffOK("model/gltf+json", []byte(`{"asset":{}}`)) {
		t.Fatal("GLTF")
	}
	if AttachmentSniffOK("application/vnd.otto.scene3d+json", []byte("[1,2]")) {
		t.Fatal("array")
	}
	if AttachmentSniffOK("application/vnd.otto.scene3d+json", []byte("<html>")) {
		t.Fatal("HTML")
	}
}
func TestSourceMediaContentPutGuards(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString
	if b, e := AttachmentDecodeContent("text/html", b64([]byte("<p>x</p>"))); e != nil || !bytes.Equal(b, []byte("<p>x</p>")) {
		t.Fatal(b, e)
	}
	if _, e := AttachmentDecodeContent("application/x-sh", b64([]byte("echo"))); e == nil {
		t.Fatal("shell")
	}
	if _, e := AttachmentDecodeContent("text/html", "!!not-b64!!"); e == nil {
		t.Fatal("base64")
	}
	if _, e := AttachmentDecodeContent("text/html", ""); e == nil {
		t.Fatal("empty")
	}
	if _, e := AttachmentDecodeContent("image/png", b64([]byte("<html>"))); e == nil {
		t.Fatal("sniff")
	}
	if _, e := AttachmentDecodeContent("application/vnd.otto.scene3d+json", b64([]byte(`{"type":"nope","version":1}`))); e == nil {
		t.Fatal("scene invalid")
	}
	if _, e := AttachmentDecodeContent("application/vnd.otto.scene3d+json", b64([]byte(designhall.EmptySceneJSON("T")))); e != nil {
		t.Fatal(e)
	}
	huge := bytes.Repeat([]byte{'a'}, AttachmentMaxRawBytes+1)
	if _, e := AttachmentDecodeContent("text/plain", b64(huge)); e == nil {
		t.Fatal("raw cap")
	}
}
func TestSourceMediaEventContentTextAndNullBinaries(t *testing.T) {
	if v := AttachmentEventContent("text/html", []byte("<p>")); v == nil || *v != "<p>" {
		t.Fatal(v)
	}
	if v := AttachmentEventContent("application/vnd.otto.scene3d+json", []byte("{}")); v == nil || *v != "{}" {
		t.Fatal(v)
	}
	if AttachmentEventContent("model/gltf-binary", []byte("glTF....")) != nil {
		t.Fatal("GLB")
	}
	if AttachmentEventContent("image/png", []byte("\x89PNG")) != nil {
		t.Fatal("PNG")
	}
	if AttachmentEventContent("text/html", bytes.Repeat([]byte{'x'}, AttachmentMaxEventContent+1)) != nil {
		t.Fatal("event cap")
	}
}
func TestSourceMediaPathWithinBlocksEscape(t *testing.T) {
	root := t.TempDir()
	if AttachmentPathWithin(root, filepath.Join(root, "../etc/passwd")) {
		t.Fatal("escape")
	}
}
func TestSourceMediaPathWithinAllowsContained(t *testing.T) {
	root := t.TempDir()
	if !AttachmentPathWithin(root, filepath.Join(root, "product/attachments/s1/a1.png")) {
		t.Fatal("contained")
	}
}
func TestSourceMediaFilenameStripsPathComponents(t *testing.T) {
	if AttachmentFilename("../../etc/passwd") != "passwd" {
		t.Fatal("Unix")
	}
	if AttachmentFilename(`C:\Windows\evil.exe`) != "evil.exe" {
		t.Fatal("Windows")
	}
	if AttachmentFilename("  plain.png  ") != "plain.png" {
		t.Fatal("trim")
	}
	if AttachmentFilename("..") != "attachment" {
		t.Fatal("parent")
	}
}
func TestSourceMediaActiveAttachmentTypesSandboxed(t *testing.T) {
	for _, m := range []string{"text/html", "image/svg+xml", "text/html; charset=utf-8", "application/xml", "text/plain", ""} {
		if !AttachmentNeedsCSPSandbox(m) {
			t.Fatal(m)
		}
	}
	for _, m := range []string{"image/png", "IMAGE/JPEG", "application/pdf", "video/mp4", "audio/mpeg"} {
		if AttachmentNeedsCSPSandbox(m) {
			t.Fatal(m)
		}
	}
	if !bytes.HasPrefix([]byte(AttachmentCSP), []byte("sandbox")) {
		t.Fatal(AttachmentCSP)
	}
}
func TestMediaContainmentResolvesOwnedSymlinksBeforeRemainingParents(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if e := os.Symlink(outside, filepath.Join(root, "link")); e != nil {
		t.Fatal(e)
	}
	if AttachmentPathWithin(root, filepath.Join(root, "link/missing/new")) {
		t.Fatal("symlink escape")
	}
	if !AttachmentPathWithin(root, root+"/missing/../inside/new") {
		t.Fatal("missing path fold")
	}
	if _, e := AttachmentDecodeContent("text/plain", "YQ==\nYQ=="); e == nil {
		t.Fatal("Rust STANDARD rejects interior newline")
	}
}
