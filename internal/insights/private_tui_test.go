package insights

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"otto/internal/sessionmanager"
	"strings"
	"testing"
)

func TestPrivateProviderFramingPreservesLongMultilinePasteBeforeEnter(t *testing.T) {
	prompt := strings.Repeat("real private prompt café — longer than canonical line limits ", 400) + "\n\nNever write directly to the final manifest."
	wire := append(sessionmanager.BracketedPaste(prompt), '\r')
	wire = append(wire, []byte("next")...)
	reader := bufio.NewReaderSize(bytes.NewReader(wire), 16)
	var echo bytes.Buffer
	got, e := readPrivatePaste(reader, &echo)
	if e != nil || got != prompt {
		t.Fatalf("full bracketed prompt lost: bytes=%d expected=%d error=%v", len(got), len(prompt), e)
	}
	if !strings.Contains(echo.String(), "[Pasted Content ") {
		t.Fatal("no real TUI paste echo for verified dispatch")
	}
	rest, e := io.ReadAll(reader)
	if e != nil || string(rest) != "next" {
		t.Fatalf("consumed beyond dispatch: %q %v", rest, e)
	}
}
func TestPrivateProviderFramingRequiresCompletePasteAndDispatch(t *testing.T) {
	for _, wire := range []string{"", "plain\r", "\x1b[200~partial", "\x1b[200~complete\x1b[201~"} {
		t.Run(wire, func(t *testing.T) {
			var echo bytes.Buffer
			if _, e := readPrivatePaste(bufio.NewReader(strings.NewReader(wire)), &echo); e == nil {
				t.Fatal("incomplete paste/dispatch accepted")
			}
		})
	}
}

// readPrivatePaste models a raw TUI: complete framed paste is buffered and
// visibly acknowledged before Enter dispatches it. Newlines inside paste are data.
func readPrivatePaste(reader *bufio.Reader, echo io.Writer) (string, error) {
	start := make([]byte, len("\x1b[200~"))
	if _, e := io.ReadFull(reader, start); e != nil {
		return "", e
	}
	if string(start) != "\x1b[200~" {
		return "", fmt.Errorf("private TUI expected bracketed paste, got %q", start)
	}
	var body []byte
	for {
		b, e := reader.ReadByte()
		if e != nil {
			return "", e
		}
		body = append(body, b)
		if bytes.HasSuffix(body, []byte("\x1b[201~")) {
			body = body[:len(body)-len("\x1b[201~")]
			break
		}
	}
	if _, e := fmt.Fprintf(echo, "\r\n[Pasted Content %d chars]", len(body)); e != nil {
		return "", e
	}
	b, e := reader.ReadByte()
	if e != nil {
		return "", e
	}
	if b != '\r' {
		return "", fmt.Errorf("private TUI expected Enter after paste, got %q", b)
	}
	return string(body), nil
}
