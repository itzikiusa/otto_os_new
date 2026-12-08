package workbenchhttp

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIndependentWorkbenchSVGHeaderMustPassSourceHeaderToStr(t *testing.T) {
	f := privateFixture(t)
	for _, declared := range []string{"image/svg+xml; x=\x80", "image/svg+xml; x=é", "image/svg+xml; x=\x7f"} {
		req := httptest.NewRequest("POST", base+"/assets", strings.NewReader("<svg/>"))
		req.Header.Set("Authorization", "Bearer "+f.tokens["alice"])
		req.Header.Set("Content-Type", declared)
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, req)
		if w.Code != 400 {
			t.Fatalf("non-ASCII/DEL header must fail source HeaderValue.to_str before SVG detection: status %d", w.Code)
		}
	}
}

func TestIndependentWorkbenchInvalidDeclarationStillAllowsMagicPNG(t *testing.T) {
	f := privateFixture(t)
	req := httptest.NewRequest("POST", base+"/assets", strings.NewReader("\x89PNG\r\n\x1a\n"))
	req.Header.Set("Authorization", "Bearer "+f.tokens["alice"])
	req.Header.Set("Content-Type", "image/svg+xml; x=\x80")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	if w.Code != 201 {
		t.Fatalf("source ignores invalid declaration but accepts image magic: %d", w.Code)
	}
}
