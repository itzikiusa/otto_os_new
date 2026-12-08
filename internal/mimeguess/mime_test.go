package mimeguess

import "testing"

func TestSourceInventoryAndLookupSemantics(t *testing.T) {
	if ExtensionCount() != 1408 {
		t.Fatal("source table inventory", ExtensionCount())
	}
	for path, want := range map[string]string{"index.html": "text/html", "a.js": "text/javascript", "a.mjs": "application/javascript", "a.MAP": "text/plain", "font.woff2": "font/woff2", "a.glb": "model/gltf-binary", "a.hdr": "image/vnd.radiance", "a.wasm": "application/wasm", "manifest.webmanifest": "application/manifest+json", ".json": "application/octet-stream", "no-extension": "application/octet-stream", "unknown.otto-unknown": "application/octet-stream", "name.": "application/octet-stream", "dir.dot/name": "application/octet-stream", "dir/.json": "application/octet-stream", "a.Jſ": "text/javascript", "archive.TAR": "application/x-tar", "script.SMIL": "application/smil+xml"} {
		if got := ForPath(path); got != want {
			t.Fatalf("%q=%q want %q", path, got, want)
		}
	}
}
