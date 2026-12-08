package apiclient

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"strings"
	"testing"
)

func TestMultipartFilenameSubstitutionAndMIME(t *testing.T) {
	fields, err := json.Marshal([]map[string]any{
		{"key": "{{text_key}}", "type": "text", "value": "hello-{{who}}"},
		{"key": "{{pdf_key}}", "type": "file", "filename": "{{pdf_name}}", "value": base64.StdEncoding.EncodeToString([]byte("%PDF-1.7"))},
		{"key": "img", "type": "file", "filename": "{{img_prefix}}.PNG", "value": base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G'})},
	})
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{
		"text_key":   "summary",
		"who":        "otto",
		"pdf_key":    "attachment",
		"pdf_name":   "quarterly-report.pdf",
		"img_prefix": "chart",
	}
	body, ct, err := prepareBody(ExecuteRequest{BodyMode: "multipart", Body: string(fields)}, vars)
	if err != nil {
		t.Fatalf("prepareBody multipart failed: %v", err)
	}
	mediaType, params, err := mime.ParseMediaType(ct)
	if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" {
		t.Fatalf("unexpected multipart content-type: %q err=%v", ct, err)
	}
	mr := multipart.NewReader(strings.NewReader(body), params["boundary"])
	type seenPart struct {
		name, filename, contentType, data string
	}
	var parts []seenPart
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(p)
		parts = append(parts, seenPart{
			name:        p.FormName(),
			filename:    p.FileName(),
			contentType: p.Header.Get("Content-Type"),
			data:        string(raw),
		})
	}
	if len(parts) != 3 {
		t.Fatalf("expected 3 multipart parts, got %d: %+v", len(parts), parts)
	}
	if parts[0].name != "summary" || parts[0].data != "hello-otto" {
		t.Fatalf("unexpected text part: %+v", parts[0])
	}
	if parts[1].name != "attachment" || parts[1].filename != "quarterly-report.pdf" || parts[1].contentType != "application/pdf" || parts[1].data != "%PDF-1.7" {
		t.Fatalf("templated filename did not resolve MIME application/pdf: %+v", parts[1])
	}
	if parts[2].name != "img" || parts[2].filename != "chart.PNG" || parts[2].contentType != "image/png" || parts[2].data != string([]byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("case-insensitive templated filename did not resolve MIME image/png: %+v", parts[2])
	}
}
