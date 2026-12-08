package redis

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestScanLiteralPrefixCapsAndSparseRoundBudget(t *testing.T) {
	if got := globEscape(`a*[b]?\`); got != `a\*\[b\]\?\\` {
		t.Fatal(got)
	}
	for _, sparse := range []bool{false, true} {
		t.Run(fmt.Sprint(sparse), func(t *testing.T) {
			conn, peer := pipeFixture(t, func(cmd []string) string {
				if cmd[0] != "SCAN" {
					t.Errorf("unexpected command %v", cmd)
				}
				if sparse {
					return "*2\r\n$1\r\n1\r\n*0\r\n"
				}
				return "*2\r\n$1\r\n0\r\n*3\r\n$1\r\nz\r\n$3\r\na:x\r\n$1\r\nb\r\n"
			})
			c, e := fromStream(context.Background(), conn, "", "", 0, defaultLimits(), time.Second)
			if e != nil {
				t.Fatal(e)
			}
			defer c.close()
			pattern := "a\\**"
			keys, more, e := scanKeys(context.Background(), c, &pattern, 2)
			if e != nil || !more {
				t.Fatal(keys, more, e)
			}
			if sparse {
				if len(keys) != 0 || peer.count("SCAN") != 80 {
					t.Fatal("sparse scan round budget", len(keys), peer.count("SCAN"))
				}
			} else {
				if !reflect.DeepEqual(keys, []string{"z", "a:x"}) {
					t.Fatal(keys)
				}
				commands := peer.protocolCommands()
				if !reflect.DeepEqual(commands[0], []string{"SCAN", "0", "MATCH", pattern, "COUNT", "500"}) {
					t.Fatal("literal filtered scan changed")
				}
			}
		})
	}
}
func TestKeyMetadataPipelineDegradesOnlyFailedFieldAndUsesBoundedPreview(t *testing.T) {
	conn, peer := pipeFixture(t, func(cmd []string) string {
		switch cmd[0] {
		case "TYPE":
			return "+list\r\n"
		case "TTL":
			return ":-1\r\n"
		case "OBJECT":
			return "-NOPERM denied\r\n"
		case "LLEN":
			return ":2\r\n"
		case "LRANGE":
			return "*2\r\n$1\r\na\r\n$1\r\nb\r\n"
		}
		return "-ERR unexpected\r\n"
	})
	c, e := fromStream(context.Background(), conn, "", "", 0, defaultLimits(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer c.close()
	ty, ttl, encoding := keyHeader(context.Background(), c, "fixture")
	if ty != "list" || ttl != -1 || encoding != nil {
		t.Fatal("header degraded successful sibling", ty, ttl, encoding)
	}
	n, preview := lengthPreview(context.Background(), c, "fixture", ty)
	if n == nil || *n != 2 || !reflect.DeepEqual(preview, []any{"a", "b"}) {
		t.Fatal(n, preview)
	}
	if fmt.Sprint(peer.protocolCommands()) != "[[TYPE fixture] [TTL fixture] [OBJECT ENCODING fixture] [LLEN fixture] [LRANGE fixture 0 50]]" {
		t.Fatal("bounded pipelined preview commands changed", peer.protocolCommands())
	}
}
func TestValueJSONPreservesSourceNumbersBinaryErrorsAndMaps(t *testing.T) {
	for _, tc := range []struct{ wire, want string }{{":9007199254740991\r\n", `9007199254740991`}, {":9007199254740992\r\n", `"9007199254740992"`}, {":-9223372036854775808\r\n", `"-9223372036854775808"`}, {",inf\r\n", `"inf"`}, {",-inf\r\n", `"-inf"`}, {",nan\r\n", `"nan"`}, {",3.5\r\n", `3.5`}, {"$1\r\n\xff\r\n", `"/w=="`}, {"*2\r\n:1\r\n-ERR failed\r\n", `[1,"(error) ResponseError: failed"]`}, {"%1\r\n*2\r\n:1\r\n:2\r\n$1\r\nx\r\n", `{"[1,2]":"x"}`}, {"|0\r\n$1\r\nx\r\n", `"x"`}, {"_\r\n", `null`}, {"#t\r\n", `true`}} {
		v, e := decode(bufio.NewReader(strings.NewReader(tc.wire)))
		if e != nil {
			t.Fatal(e)
		}
		b, e := json.Marshal(valueJSON(v))
		if e != nil || string(b) != tc.want {
			t.Fatal(strings.TrimSpace(tc.wire), string(b), tc.want, e)
		}
	}
}

// These behaviors come from the pinned redis-rs1.7.1 native decoder, in addition
// to Otto's envelope validator. They are intentionally not stricter RESP rules.
func TestPinnedSourceRedisClientDecoderQuirks(t *testing.T) {
	for _, tc := range []struct{ wire, want string }{
		{": 42 \r\n", `42`},
		{", 3.5 \r\n", `3.5`},
		{"_ignored\r\n", `null`},
		{"=5\r\nx:abc\r\n", `"abc"`},
		{">0\r\n", `[""]`},
		{">-1\r\n", `[""]`},
		{"=6\r\ntxt:\xff\xff\r\n", `"��"`},
	} {
		v, err := decode(bufio.NewReader(strings.NewReader(tc.wire)))
		if err != nil {
			t.Errorf("source-accepted %q rejected: %v", tc.wire, err)
			continue
		}
		raw, err := json.Marshal(valueJSON(v))
		if err != nil || string(raw) != tc.want {
			t.Errorf("%q got %s want %s (%v)", tc.wire, raw, tc.want, err)
		}
	}
	for _, wire := range []string{"+\xff\r\n", "-ERR \xff\r\n", "(\xff\r\n", ">1\r\n:1\r\n"} {
		if _, err := decode(bufio.NewReader(strings.NewReader(wire))); err == nil {
			t.Errorf("source-invalid decoder input accepted: %q", wire)
		}
	}
}
func TestPinnedSourceServerErrorDisplay(t *testing.T) {
	for _, tc := range []struct{ wire, want string }{
		{"-ERR fixture\r\n", "ResponseError: fixture"},
		{"-NOPERM denied\r\n", "NoPerm: denied"},
		{"-EXECABORT aborted\r\n", "ExecAbort: aborted"},
		{"-LOADING busy\r\n", "BusyLoading: busy"},
		{"-NOSCRIPT missing\r\n", "NoScript: missing"},
		{"-MOVED target\r\n", "Moved: target"},
		{"-ASK target\r\n", "Ask: target"},
		{"-TRYAGAIN retry\r\n", "TryAgain: retry"},
		{"-CLUSTERDOWN unavailable\r\n", "ClusterDown: unavailable"},
		{"-CROSSSLOT keys\r\n", "CrossSlot: keys"},
		{"-MASTERDOWN unavailable\r\n", "MasterDown: unavailable"},
		{"-READONLY replica\r\n", "ReadOnly: replica"},
		{"-NOTBUSY idle\r\n", "NotBusy: idle"},
		{"-NOSUB idle\r\n", "NoSub: idle"},
		{"-WRONGPASS denied\r\n", `"WRONGPASS": denied`},
		{"-ERR\r\n", "ResponseError"},
	} {
		v, err := decode(bufio.NewReader(strings.NewReader(tc.wire)))
		if err != nil {
			t.Fatal(err)
		}
		if err = v.serverError(); err == nil || err.Error() != tc.want {
			t.Errorf("%q display got %v want %q", tc.wire, err, tc.want)
		}
		if valueJSON(v) != "(error) "+tc.want {
			t.Errorf("nested error display differs: %v", valueJSON(v))
		}
	}
}

func TestPinnedSourceTypedValueConversions(t *testing.T) {
	for _, tc := range []struct {
		wire, want string
		ok         bool
	}{
		{":42\r\n", "42", true}, {",3.5\r\n", "3.5", true}, {"(123\r\n", "", false}, {"$1\r\n\xff\r\n", "", false},
	} {
		v := mustValue(t, tc.wire)
		got, ok := v.stringValue()
		if got != tc.want || ok != tc.ok {
			t.Errorf("string conversion %q got %q,%t want %q,%t", tc.wire, got, ok, tc.want, tc.ok)
		}
	}
	for _, tc := range []struct {
		wire string
		want int64
	}{
		{",3.5\r\n", 3}, {",nan\r\n", 0}, {",inf\r\n", 9223372036854775807}, {",-inf\r\n", -9223372036854775808},
	} {
		v := mustValue(t, tc.wire)
		got, ok := v.integer()
		if !ok || got != tc.want {
			t.Errorf("numeric conversion %q got %d,%t want %d", tc.wire, got, ok, tc.want)
		}
	}
}

func TestAllBoundedSourceTypePreviewsAndCursorCaps(t *testing.T) {
	for _, ty := range []string{"string", "hash", "list", "set", "zset", "stream", "ReJSON-RL", "TSDB-TYPE", "unknown"} {
		t.Run(ty, func(t *testing.T) {
			wire, peer := pipeFixture(t, func(cmd []string) string {
				switch cmd[0] {
				case "STRLEN", "HLEN", "LLEN", "SCARD", "ZCARD", "XLEN":
					return ":2\r\n"
				case "GETRANGE", "JSON.GET":
					return bulk("hello")
				case "LRANGE", "ZRANGE", "TS.GET":
					return "*2\r\n" + bulk("a") + bulk("b")
				case "XRANGE":
					return "*1\r\n*2\r\n" + bulk("1-0") + "*2\r\n" + bulk("field") + bulk("value")
				case "HSCAN":
					return "*2\r\n$1\r\n0\r\n*2\r\n" + bulk("field") + bulk("value")
				case "SSCAN":
					out := "*2\r\n$1\r\n0\r\n*60\r\n"
					for i := 0; i < 60; i++ {
						out += bulk(fmt.Sprint(i))
					}
					return out
				}
				return "-ERR unsupported fixture\r\n"
			})
			c, err := fromStream(context.Background(), wire, "", "", 0, defaultLimits(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.close()
			n, preview := lengthPreview(context.Background(), c, "fixture", ty)
			if (ty == "ReJSON-RL" || ty == "TSDB-TYPE" || ty == "unknown") != (n == nil) {
				t.Fatal("source length support changed", n)
			}
			switch ty {
			case "string", "ReJSON-RL":
				if preview != "hello" {
					t.Fatal(preview)
				}
			case "hash":
				if !reflect.DeepEqual(preview, map[string]any{"field": "value"}) {
					t.Fatal(preview)
				}
			case "set":
				if len(preview.([]any)) != 50 {
					t.Fatal("SSCAN preview not capped")
				}
			case "unknown":
				if preview != nil {
					t.Fatal(preview)
				}
			}
			commands := peer.protocolCommands()
			joined := fmt.Sprint(commands)
			for _, forbidden := range []string{"HGETALL", "SMEMBERS", " KEYS "} {
				if strings.Contains(joined, forbidden) {
					t.Fatal("unbounded preview command", joined)
				}
			}
			switch ty {
			case "string":
				if !strings.Contains(joined, "GETRANGE fixture 0 1048575") {
					t.Fatal(joined)
				}
			case "zset":
				if !strings.Contains(joined, "ZRANGE fixture 0 50 WITHSCORES") {
					t.Fatal(joined)
				}
			case "stream":
				if !strings.Contains(joined, "XRANGE fixture - + COUNT 50") {
					t.Fatal(joined)
				}
			case "hash", "set":
				if !strings.Contains(joined, "COUNT 200") {
					t.Fatal(joined)
				}
			}
		})
	}
}
