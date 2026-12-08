package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestArchivedConversationPage(t *testing.T) {
	cursor := uint64(25)
	for _, test := range []struct {
		name  string
		input archivePage
		want  pagePlan
	}{
		{
			name: "older page uses the exclusive cursor and original turn order",
			input: archivePage{Base: 5, Before: &cursor, Limit: 2, ByteBudget: 100, LineBudget: 100,
				Turns: [][3]uint64{{0, 1, 1}, {17, 10, 1}, {9, 10, 1}, {25, 10, 1}}},
			want: pagePlan{Indices: []int{1, 2}, Cursor: "17", HasEarlier: true},
		},
		{
			name: "always keep whole newest turn including oversize",
			input: archivePage{Limit: 500, ByteBudget: 50, LineBudget: 40,
				Turns: [][3]uint64{{0, 1, 1}, {10, 20, 10}, {20, 500, 10}}},
			want: pagePlan{Indices: []int{2}, Cursor: "20", HasEarlier: true},
		},
		{
			name: "lines can stop a page even when byte estimate fits",
			input: archivePage{Limit: 500, ByteBudget: 800, LineBudget: 20,
				Turns: [][3]uint64{{0, 50, 1}, {10, 20, 10}, {20, 100, 20}}},
			want: pagePlan{Indices: []int{2}, Cursor: "20", HasEarlier: true},
		},
		{
			name: "empty saved window keeps a physical continuation",
			input: archivePage{Base: 50, Before: &cursor, Limit: 10, ByteBudget: 50, LineBudget: 50,
				Turns: [][3]uint64{{60, 1, 1}}},
			want: pagePlan{Indices: []int{}, Cursor: "50", HasEarlier: true},
		},
		{
			name:  "empty whole fold echoes the requested cursor",
			input: archivePage{Before: &cursor, Limit: 10, ByteBudget: 50, LineBudget: 50},
			want:  pagePlan{Indices: []int{}, Cursor: "25"},
		},
		{
			name: "exact limits are inclusive and the oldest page has no earlier",
			input: archivePage{Limit: 2, ByteBudget: 50, LineBudget: 40,
				Turns: [][3]uint64{{0, 20, 15}, {10, 30, 25}}},
			want: pagePlan{Indices: []int{0, 1}, Cursor: "0"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire, err := json.Marshal(map[string]any{"version": 1, "input": test.input})
			if err != nil {
				t.Fatal(err)
			}
			got := process(wire)
			if got.Error != "" || !reflect.DeepEqual(got.Output, &test.want) {
				t.Fatalf("got %#v/%q, want %#v", got.Output, got.Error, test.want)
			}
		})
	}
}

func TestLargeIdenticalPagesReuseDecisionWithoutCachingSampledMeasurement(t *testing.T) {
	input := archivePage{Limit: 20, ByteBudget: 1 << 21, LineBudget: 10000}
	for index := range 800 {
		input.Turns = append(input.Turns, [3]uint64{uint64(index * 5), 1000, 20})
	}
	encode := func(trace string) []byte {
		req := request{Version: 1, Input: &input, Telemetry: json.RawMessage(trace)}
		wire, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		return wire
	}
	var cache pageCache
	first := cache.process(encode("null"))
	second := cache.process(encode("null"))
	if first.Output == nil || first.Output != second.Output {
		t.Fatal("large identical page selected twice")
	}
	input.Limit = 17
	changed := cache.process(encode("null"))
	if changed.Output == nil || changed.Output == first.Output || len(changed.Output.Indices) != 17 {
		t.Fatal("changed request used the prior selection")
	}
	const sample = `{"traceparent":"00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01"}`
	for range 2 {
		got := cache.process(encode(sample))
		if got.Telemetry == nil || got.Telemetry.DurationNS == 0 || len(got.Output.Indices) != 17 {
			t.Fatal("sampled page did not record a fresh measurement")
		}
	}
}
