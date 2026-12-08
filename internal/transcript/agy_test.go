package transcript

import (
	"reflect"
	"strings"
	"testing"
)

func protoVarint(v uint64) []byte {
	out := []byte{}
	for {
		b := byte(v & 127)
		v >>= 7
		if v != 0 {
			b |= 128
		}
		out = append(out, b)
		if v == 0 {
			return out
		}
	}
}
func protoInt(field uint64, v uint64) []byte { return append(protoVarint(field<<3), protoVarint(v)...) }
func protoBytes(field uint64, v []byte) []byte {
	out := protoVarint(field<<3 | 2)
	out = append(out, protoVarint(uint64(len(v)))...)
	return append(out, v...)
}
func protoJoin(values ...[]byte) []byte {
	out := []byte{}
	for _, v := range values {
		out = append(out, v...)
	}
	return out
}
func TestAgyProtobufMergeStableKeysLineageAndIncrementalSeed(t *testing.T) {
	timestamp := protoJoin(protoInt(1, 1750000000), protoInt(2, 123000000))
	trajectory := protoJoin(protoBytes(2, timestamp), protoBytes(5, []byte("parent")), protoBytes(10, []byte("root")), protoBytes(7, []byte("file:///repo")))
	usage := protoJoin(protoInt(1, 1417), protoInt(2, 100), protoInt(3, 999), protoInt(5, 20), protoInt(9, 3), protoInt(10, 7), protoBytes(11, []byte("resp")))
	gen := protoBytes(1, protoJoin(protoInt(3, 246), protoBytes(4, usage), protoBytes(19, []byte("model_placeholder_m417"))))
	step := protoJoin(protoBytes(8, timestamp), protoBytes(9, usage))
	seed := AgyParseSeed{}
	rows := ParseAgyConversationBlobsFrom("session", [][]byte{trajectory}, []AgyBlobRow{{Index: 1, Data: gen}}, []AgyBlobRow{{Index: 2, Data: step}}, &seed)
	if len(rows) != 1 || rows[0].Key != "agy:session:step:2:f9" || rows[0].Model != "gemini-4-argon" || rows[0].OutputTokens != 10 || rows[0].CompletionOutputTokens != 7 || rows[0].ReasoningTokens != 3 || rows[0].InputTokens != 100 || *rows[0].ParentSessionID != "parent" || *rows[0].RootSessionID != "root" || *rows[0].WorkspaceCWD != "/repo" || rows[0].TimestampMS != 1750000000123 {
		t.Fatal(rows)
	}
	if len(rows[0].Aliases) < 3 || rows[0].TotalTokensWithReasoning() != 130 {
		t.Fatal(rows[0])
	}
	rows2 := ParseAgyConversationBlobs("session", [][]byte{trajectory}, nil, []AgyBlobRow{{Index: 2, Data: step}})
	if len(rows2) != 1 || rows2[0].Key != rows[0].Key {
		t.Fatal(rows2)
	}
	noModelUsage := protoJoin(protoInt(2, 2), protoInt(3, 1))
	suffix := ParseAgyConversationBlobsFrom("session", nil, nil, []AgyBlobRow{{Index: 3, Data: protoBytes(9, noModelUsage)}}, &seed)
	if len(suffix) != 1 || suffix[0].Model != "gemini-4-argon" || suffix[0].TimestampMS != 1750000000123 {
		t.Fatal(suffix)
	}
}
func TestAgyModelsFallbackAndMalformedWire(t *testing.T) {
	for raw, want := range map[string]string{"MODEL_PLACEHOLDER_M417": "gemini-4-argon", "gemini 3.8 flash (medium)": "gemini-3.8-flash-medium", "MODEL_PLACEHOLDER_M26": "claude-opus-4-6", "custom Model": "custom-model"} {
		if got := NormalizeAgyModel(raw); got == nil || *got != want {
			t.Fatal(raw, got)
		}
	}
	if got := NormalizeAgyModelEnum(999); got == nil || *got != "antigravity-model-999" {
		t.Fatal(got)
	}
	if got := ParseAgyConversationBlobs("s", nil, []AgyBlobRow{{Index: 0, Data: []byte{0xff, 0xff, 0xff}}}, nil); len(got) != 0 {
		t.Fatal(got)
	}
	line := ParseAgyTranscriptLine(`{"type":"PLANNER_RESPONSE","step_index":3,"status":"DONE","created_at":"2026-01-01T00:00:00Z","token_counts":{"input_tokens":1,"output_tokens":2,"thinking_tokens":3,"cached_read_tokens":4,"ram_cache_read_tokens":5}}`)
	if line == nil || line.Usage.Output != 5 || line.Usage.CacheRead != 9 || !line.Complete || *line.DedupKey != "step:3:2026-01-01T00:00:00Z" {
		t.Fatal(line)
	}
	if ParseAgyTranscriptLine(`{"type":"PLANNER_RESPONSE","token_counts":{"input_tokens":"1"}}`) != nil {
		t.Fatal("strict count accepted")
	}
	dirs := DefaultAgyConversationDirs("/private/fakehome")
	if len(dirs) != 6 || !strings.HasPrefix(dirs[0], "/private/fakehome/") || !reflect.DeepEqual(dirs, DefaultAgyConversationDirs("/private/fakehome")) {
		t.Fatal(dirs)
	}
}

func TestAgyCheckpointFallbackModelDiffersFromRowEnum(t *testing.T) {
	ts := protoJoin(protoInt(1, 1760000123), protoInt(2, 456000000))
	usage := protoJoin(protoInt(1, 1318), protoInt(2, 10000), protoInt(3, 350), protoInt(5, 50000), protoInt(9, 50), protoInt(10, 300), protoBytes(7, []byte("bot-1")), protoBytes(11, []byte("resp-1")))
	gen := protoBytes(1, protoJoin(protoInt(3, 1318), protoBytes(4, usage), protoBytes(19, []byte("gemini-3.8-flash"))))
	step := protoJoin(protoBytes(8, ts), protoBytes(9, usage))
	checkpointUsage := protoJoin(protoInt(2, 2500), protoInt(3, 120), protoInt(5, 8000), protoInt(10, 120))
	checkpoint := protoJoin(protoBytes(1, protoInt(1, 1760000200)), protoBytes(28, protoJoin(protoBytes(2, checkpointUsage), protoBytes(4, []byte("hash")))))
	rows := ParseAgyConversationBlobs("conv", nil, []AgyBlobRow{{0, gen}}, []AgyBlobRow{{2, step}, {5, checkpoint}})
	if len(rows) != 2 || rows[0].Model != "gemini-3.8-flash-high" || rows[0].TotalTokensWithReasoning() != 60350 || rows[0].TimestampMS != 1760000123456 || rows[1].Model != "gemini-3.8-flash" || rows[1].InputTokens != 2500 || rows[1].OutputTokens != 120 || rows[1].CacheReadTokens != 8000 || rows[1].TimestampMS != 1760000200000 {
		t.Fatal(rows)
	}
}
