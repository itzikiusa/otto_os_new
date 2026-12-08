package redis

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"testing"
)

func TestSplitArgsExactBinaryAndQuotes(t *testing.T) {
	cases := []struct {
		line string
		want []string
	}{
		{`SET a "hello world"`, []string{"SET", "a", "hello world"}},
		{`SET a '' # comment`, []string{"SET", "a", ""}},
		{`SET a 'a\\b'`, []string{"SET", "a", `a\\b`}},
		{`SET a 'a\'b'`, []string{"SET", "a", "a'b"}},
		{`SET a "\n\r\t\b\a\x00\xff\q\X41"`, []string{"SET", "a", "\n\r\t\b\a\x00\xffqX41"}},
		{`SET a "\xZZ\x1"`, []string{"SET", "a", "xZZx1"}},
		{`SET a "\x+1\x-1"`, []string{"SET", "a", "x+1x-1"}},
		{`SET a#b c`, []string{"SET", "a#b", "c"}},
		{`"GET" héllo`, []string{"GET", "héllo"}},
	}
	for _, c := range cases {
		got, err := splitArgs(c.line)
		if err != nil {
			t.Fatal(c.line, err)
		}
		want := make([][]byte, len(c.want))
		for i, s := range c.want {
			want[i] = []byte(s)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s got%q want%q", c.line, got, want)
		}
	}
	for _, line := range []string{`SET a "x`, `SET a 'x`, `SET a "x"tail`, `SET a 'x'"y"`} {
		if _, err := splitArgs(line); err == nil {
			t.Fatal("accepted invalidquote", line)
		}
	}
	got, err := splitArgs(`SET a "\xff"`)
	if err != nil || !bytes.Equal(got[2], []byte{255}) {
		t.Fatal("binary byte changed", got, err)
	}
}
func TestConsoleGuardsRetainIsolatedStatefulCommands(t *testing.T) {
	for _, line := range []string{"SUBSCRIBE x", "PSUBSCRIBE x", "SSUBSCRIBE x", "UNSUBSCRIBE", "PUNSUBSCRIBE", "SUNSUBSCRIBE", "MONITOR", "SYNC", "PSYNC x 0", "RESET", "QUIT", "HELLO 3", "AUTH user pass", "CLIENT REPLY OFF", "client reply skip", "CLIENT TRACKING ON"} {
		p, _ := splitArgs(line)
		if err := refuseCommand(p); err == nil {
			t.Fatal("accepted stream/auth", line)
		}
	}
	for _, line := range []string{"SELECT 2", "MULTI", "EXEC", "DISCARD", "WATCH key", "UNWATCH", "BLPOP key 2", "XREAD BLOCK 100 STREAMS x 0", "CLIENT REPLY ON", "CLIENT TRACKING OFF", "CLIENT SETNAME test"} {
		p, _ := splitArgs(line)
		if err := refuseCommand(p); err != nil {
			t.Fatal("source-supported isolated command refused", line, err)
		}
	}
}
func TestReadOnlyAndKeysUseSameParser(t *testing.T) {
	for _, line := range []string{"# comment\nGET key", "CONFIG GET *", "ACL LOG 5", "ACL LOG", "MULTI\nGET x\nEXEC", "FT.SEARCH idx *", "HPEXPIRETIME key FIELDS 1 field", "COMMAND", "CLIENT TRACKINGINFO"} {
		if !StatementIsReadOnly(line) {
			t.Fatal("source readonly command lost", line)
		}
	}
	for _, line := range []string{"SET x y", "GET x\nDEL x", "ACL LOG RESET", "ACL LOG 5 extra", "CONFIG SET x y", "SCRIPT FLUSH", "GET 'unterminated", "unknown key"} {
		if StatementIsReadOnly(line) {
			t.Fatal("write treated readonly", line)
		}
	}
	for _, line := range []string{`"KEYS" *`, `'keys' *`, `GET x\nKEYS *`, `KEYS "unterminated`} {
		if line == `GET x\nKEYS *` {
			line = "GET x\nKEYS *"
		}
		if !StatementUsesKeys(line) {
			t.Fatal("KEYS missed", line)
		}
	}
	if StatementUsesKeys("GET keys # KEYS *") {
		t.Fatal("comment classified as KEYS")
	}
}

func TestReadOnlyAllowlistRequiresExactASCIICommandsAndSubcommands(t *testing.T) {
	for _, line := range []string{"GET|MGET key", "CONFIG GET|HELP", "ſCAN 0", "CLIENT ID|INFO"} {
		if StatementIsReadOnly(line) {
			t.Fatal("unknown command/subcommand entered source allowlist", line)
		}
	}
}

func TestCompletionCatalogExactFrozenLabelsAndSummaries(t *testing.T) {
	if len(commandCatalog) != 252 {
		t.Fatal("source command catalog count changed", len(commandCatalog))
	}
	h := sha256.New()
	for _, pair := range commandCatalog {
		for _, item := range pair {
			h.Write([]byte(item))
			h.Write([]byte{0})
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != "3d24fbdd2fa241c5d8b9fdc750ba79effee018126e449d4ccc4f781f3a4ad29e" {
		t.Fatal("source command labels/summaries/order changed")
	}
}
