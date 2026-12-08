package dependencycompat

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-git/gcfg/v2"
	gitconfig "github.com/go-git/go-git/v5/plumbing/format/config"
	"github.com/quic-go/quic-go/http3"
)

// This assignment checks the actual upstream API consumed by Gin RunQUIC.
var _ func(string, string, string, http.Handler) error = http3.ListenAndServeQUIC
var _ func(io.Reader, func(string, string, string, string, bool) error) error = gcfg.ReadWithCallback

type callbackEvent struct {
	section, subsection, key, value string
	blank                           bool
}

func TestLatestGCFGCallbackAndGitDecoderPreserveSourceValues(t *testing.T) {
	const input = "[core]\n bare\n empty =\n quote = \"hello\\nworld\"\n[remote \"origin\"]\n url = ssh://example/repo\n fetch = first\n fetch = second\n[empty]\n"
	var got []callbackEvent
	err := gcfg.ReadWithCallback(strings.NewReader(input), func(s, ss, k, v string, b bool) error { got = append(got, callbackEvent{s, ss, k, v, b}); return nil })
	if err != nil {
		t.Fatal(err)
	}
	want := []callbackEvent{{"core", "", "", "", true}, {"core", "", "bare", "", true}, {"core", "", "empty", "", false}, {"core", "", "quote", "hello\nworld", false}, {"remote", "origin", "", "", true}, {"remote", "origin", "url", "ssh://example/repo", false}, {"remote", "origin", "fetch", "first", false}, {"remote", "origin", "fetch", "second", false}, {"empty", "", "", "", true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("callbacks = %#v, want %#v", got, want)
	}
	cfg := &gitconfig.Config{}
	if err := gitconfig.NewDecoder(strings.NewReader(input)).Decode(cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Section("core").Option("quote") != "hello\nworld" || cfg.Section("remote").Subsection("origin").Option("url") != "ssh://example/repo" {
		t.Fatalf("decoded source values changed: %#v", cfg)
	}
	if got := cfg.Section("remote").Subsection("origin").OptionAll("fetch"); !reflect.DeepEqual(got, []string{"first", "second"}) {
		t.Fatalf("multivalue options = %#v", got)
	}
}

// These malformed cases are the original go-git decoder regression inputs.
// gcfg v2 intentionally allows empty quoted subsections by default; select the
// same explicit compatibility policy as the migrated Git decoder for all13.
func TestLatestGCFGAndGitDecoderRejectMalformedSourceInputs(t *testing.T) {
	for _, input := range []string{"key=value\n[section]\nkey=value", "[]\nkey=value", "[remote \"\"]\nkey=value", "[remote origin\"]\nkey=value", "[remote \"origin]\nkey=value", "[remote]garbage\nkey=value", "[remote \"origin\"]garbage\nkey=value", "---", "????", "[sect\nkey=value", "sect]\nkey=value", "[section]key=\"value", "[section]key=value\""} {
		t.Run(input, func(t *testing.T) {
			if err := gcfg.ReadWithCallbackOptions(strings.NewReader(input), func(string, string, string, string, bool) error { return nil }, gcfg.ReadOptions{RejectEmptySubsections: true}); err == nil {
				t.Fatal("gcfg accepted malformed source config")
			}
			if err := gitconfig.NewDecoder(strings.NewReader(input)).Decode(&gitconfig.Config{}); err == nil {
				t.Fatal("Git decoder accepted malformed source config")
			}
		})
	}
}

type failedReader struct{ err error }

func (r failedReader) Read([]byte) (int, error) { return 0, r.err }

func TestLatestGCFGPreservesReaderAndCallbackErrors(t *testing.T) {
	sentinel := errors.New("reader failure")
	if err := gcfg.ReadWithCallback(failedReader{sentinel}, func(string, string, string, string, bool) error { t.Fatal("callback after failed read"); return nil }); !errors.Is(err, sentinel) {
		t.Fatalf("read error = %v", err)
	}
	calls := 0
	err := gcfg.ReadWithCallback(strings.NewReader("[one]\nkey=value\n[two]\nkey=value\n"), func(string, string, string, string, bool) error { calls++; return sentinel })
	if !errors.Is(err, sentinel) || calls != 1 {
		t.Fatalf("callback error = %v, calls=%d", err, calls)
	}
	if err := gitconfig.NewDecoder(failedReader{sentinel}).Decode(&gitconfig.Config{}); !errors.Is(err, sentinel) {
		t.Fatalf("Git read error = %v", err)
	}
}

// Upstream loads certificates before opening a UDP socket. Missing certificate
// inputs verify the actual Gin→http3 path without opening any listener.
func TestLatestQUICGinPreservesCertificateFailureBeforeListen(t *testing.T) {
	certificate := filepath.Join(t.TempDir(), "missing.crt")
	err := gin.New().RunQUIC("127.0.0.1:0", certificate, filepath.Join(t.TempDir(), "missing.key"))
	var pathError *os.PathError
	if !errors.As(err, &pathError) || pathError.Path != certificate || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("RunQUIC certificate failure = %v", err)
	}
}
