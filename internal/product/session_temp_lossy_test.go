package product

import (
	"otto/internal/productrepo"
	"testing"
)

// Source modules.rs866 converts ONLY the selected std::temp_dir fallback with
// PathBuf.to_string_lossy. Raw OS capture and explicit String fields are separate.
func TestSessionContextSourceTempFallbackLossyUTF8(t *testing.T) {
	for _, tc := range []struct{ name, raw, want string }{
		{"invalid bytes", "/tmp/\xff\xfe", "/tmp/\ufffd\ufffd"},
		{"truncated UTF8 prefix", "/tmp/\xe2\x82", "/tmp/\ufffd"},
		{"invalid separator", "/tmp/\xe2(\xa1", "/tmp/\ufffd(\ufffd"},
		{"empty", "", ""},
		{"raw alias dotdot", "/tmp/alias/../root", "/tmp/alias/../root"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := tc.raw
			req := injectSessionCreateRequest(productrepo.ProductStory{}, "claude", raw, InjectSessionRequest{})
			if req.CWD == nil {
				t.Fatal("nil fallback CWD")
			}
			if *req.CWD != tc.want {
				t.Fatalf("fallback CWD %q want%q", *req.CWD, tc.want)
			}
			if raw != tc.raw {
				t.Fatal("capture mutated")
			}
			story := productrepo.ProductStory{CWD: ptr("/story/alias/../chosen")}
			req = injectSessionCreateRequest(story, "claude", raw, InjectSessionRequest{})
			if *req.CWD != *story.CWD {
				t.Fatal("story precedence changed")
			}
			req = injectSessionCreateRequest(story, "claude", raw, InjectSessionRequest{CWD: ptr("")})
			if *req.CWD != "" {
				t.Fatal("explicit empty request changed")
			}
		})
	}
}
