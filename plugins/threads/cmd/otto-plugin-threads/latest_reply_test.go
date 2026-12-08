package main

import (
	"encoding/json"
	"testing"
)

func TestLatestThreadReply(t *testing.T) {
	for _, tt := range []struct {
		name string
		wire string
		want string
	}{
		{
			name: "choose newest turn with a root answer and preserve ordinal ties",
			wire: `{"version":1,"input":{"latest_reply":{"turns":[[{"ordinal":2,"text":"old"}],[{"ordinal":7,"text":"  whole answer  "},{"ordinal":5,"text":"first"},{"ordinal":5,"text":"tied"},{"ordinal":3,"text":"excluded child","child":true}],[{"ordinal":1,"text":"\u0085\t\u2003"}]]}}}`,
			want: "first\n\ntied\n\n  whole answer  ",
		},
		{
			name: "no eligible reply",
			wire: `{"version":1,"input":{"latest_reply":{"turns":[[],[{"ordinal":9,"text":"only child","child":true}],[{"ordinal":1,"text":"  \r\n"}]]}}}`,
		},
		{
			name: "empty session",
			wire: `{"version":1,"input":{"latest_reply":{"turns":[]}}}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var cache historyCache
			got := cache.process([]byte(tt.wire))
			if got.Error != "" || got.Output != tt.want {
				t.Fatalf("worker output %#v, error %q; want %q", got.Output, got.Error, tt.want)
			}
			wire, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			var envelope struct {
				Output *string
			}
			if err := json.Unmarshal(wire, &envelope); err != nil || envelope.Output == nil || *envelope.Output != tt.want {
				t.Fatalf("invalid result envelope: %s (%v)", wire, err)
			}
		})
	}
}

func TestLatestThreadReplyCannotBeCombinedWithAnotherOperation(t *testing.T) {
	got := process([]byte(`{"version":1,"input":{"latest_reply":{"turns":[]},"items":[{"kind":"file_change"}]}}`))
	if got.Error != "invalid worker request" {
		t.Fatalf("expected rejection, got %+v", got)
	}
}
