package cadence

import (
	"strings"
	"testing"
)

const (
	testDestNoneDigest   = "ff0f08b1aa6194023a4e4fadb848e1a977cb9f23c42b5d9cda8ea2552d9d1f73"
	testDestSlackADigest = "67835d52d23ccb9556612209774581832da3b0c806ca3c340ab55931b2f77571"
	testDestSlackBDigest = "11dc590f59bb1afdd7ab8e0556332a42faab801e0784cc45e7b5711306e03f4b"
)

func strPtr(s string) *string { return &s }

func TestReportHashMatchesRustVectorsAndUnicodeWhitespace(t *testing.T) {
	if got := ReportHash("hello world"); got != "s1:b94d27b9934d3e08" {
		t.Fatalf("got %q, want s1:b94d27b9934d3e08", got)
	}
	if got := ReportHash("  hello\n\n world \t"); got != "s1:b94d27b9934d3e08" {
		t.Fatalf("whitespace variant mismatch: got %q", got)
	}
	r1 := "# Daily Check\n\nAll systems nominal.\n\n---\n\nDetails: 0 alerts."
	r2 := "  #   Daily Check\u00a0\n\nAll\tsystems\u2003nominal.\n---\nDetails:  0  alerts.  "
	if got := ReportHash(r1); got != "s1:85fe813860ff9253" {
		t.Fatalf("r1 hash: got %q, want s1:85fe813860ff9253", got)
	}
	if got := ReportHash(r2); got != "s1:85fe813860ff9253" {
		t.Fatalf("r2 Unicode whitespace hash: got %q, want s1:85fe813860ff9253", got)
	}
	if ReportHash("hello world") == ReportHash("hello worlds") {
		t.Fatal("distinct reports produced equal hashes")
	}
}

func TestPlanDeliveryDeduplicationNoneSuppressedAndModes(t *testing.T) {
	wantSlackAHash := "d1:" + testDestSlackADigest + ":s1:b94d27b9934d3e08"
	wantSlackBHash := "d1:" + testDestSlackBDigest + ":s1:b94d27b9934d3e08"
	wantNoneHash := "d1:" + testDestNoneDigest + ":s1:b94d27b9934d3e08"

	cases := []struct {
		name string
		in   DeliveryInput
		want DeliveryPlan
	}{
		{
			name: "scheduled_none_destination_never_sets_skipped_without_baseline",
			in: DeliveryInput{
				DestinationDigest: testDestNoneDigest,
				DestinationKind:   "none",
				Mode:              "scheduled",
				Report:            "hello world",
			},
			want: DeliveryPlan{
				ReportHash:      wantNoneHash,
				Unchanged:       false,
				Deliver:         false,
				SkippedDelivery: false,
			},
		},
		{
			name: "directed_none_destination_keeps_skipped_false_for_chat_turn_parity",
			in: DeliveryInput{
				DestinationDigest: testDestNoneDigest,
				DestinationKind:   "none",
				Mode:              "directed",
				Report:            "  hello\n\tworld  ",
			},
			want: DeliveryPlan{
				ReportHash:      wantNoneHash,
				Unchanged:       false,
				Deliver:         false,
				SkippedDelivery: false,
			},
		},
		{
			name: "first_scheduled_run_on_slack_delivers",
			in: DeliveryInput{
				DestinationDigest: testDestSlackADigest,
				DestinationKind:   "slack",
				Mode:              "scheduled",
				Report:            "hello world",
			},
			want: DeliveryPlan{
				ReportHash:      wantSlackAHash,
				Unchanged:       false,
				Deliver:         true,
				SkippedDelivery: false,
			},
		},
		{
			name: "unchanged_whitespace_variant_suppresses_delivery",
			in: DeliveryInput{
				DestinationDigest: testDestSlackADigest,
				DestinationKind:   "slack",
				Mode:              "scheduled",
				Report:            "  hello\n\t world  ",
				PrevReportHash:    strPtr(wantSlackAHash),
			},
			want: DeliveryPlan{
				ReportHash:      wantSlackAHash,
				Unchanged:       true,
				Deliver:         false,
				SkippedDelivery: true,
			},
		},
		{
			name: "destination_change_causes_fresh_delivery",
			in: DeliveryInput{
				DestinationDigest: testDestSlackBDigest,
				DestinationKind:   "slack",
				Mode:              "scheduled",
				Report:            "hello world",
				PrevReportHash:    strPtr(wantSlackAHash),
			},
			want: DeliveryPlan{
				ReportHash:      wantSlackBHash,
				Unchanged:       false,
				Deliver:         true,
				SkippedDelivery: false,
			},
		},
		{
			name: "legacy_unqualified_hash_causes_fresh_delivery",
			in: DeliveryInput{
				DestinationDigest: testDestSlackADigest,
				DestinationKind:   "slack",
				Mode:              "scheduled",
				Report:            "hello world",
				PrevReportHash:    strPtr("s1:b94d27b9934d3e08"),
			},
			want: DeliveryPlan{
				ReportHash:      wantSlackAHash,
				Unchanged:       false,
				Deliver:         true,
				SkippedDelivery: false,
			},
		},
		{
			name: "unprefixed_sha256_under_d1_prefix_matches",
			in: DeliveryInput{
				DestinationDigest: testDestSlackADigest,
				DestinationKind:   "slack",
				Mode:              "scheduled",
				Report:            "hello world",
				PrevReportHash:    strPtr("d1:" + testDestSlackADigest + ":b94d27b9934d3e08"),
			},
			want: DeliveryPlan{
				ReportHash:      wantSlackAHash,
				Unchanged:       true,
				Deliver:         false,
				SkippedDelivery: true,
			},
		},
		{
			name: "possible_legacy_siphash_under_d1_defers_to_host",
			in: DeliveryInput{
				DestinationDigest: testDestSlackADigest,
				DestinationKind:   "slack",
				Mode:              "scheduled",
				Report:            "hello world",
				PrevReportHash:    strPtr("d1:" + testDestSlackADigest + ":0123456789abcdef"),
			},
			want: DeliveryPlan{
				ReportHash:             wantSlackAHash,
				Unchanged:              false,
				Deliver:                true,
				SkippedDelivery:        false,
				LegacySipHashCandidate: true,
			},
		},
		{
			name: "proactive_run_always_suppresses_outward_delivery",
			in: DeliveryInput{
				DestinationDigest: testDestSlackADigest,
				DestinationKind:   "slack",
				Mode:              "proactive",
				Report:            "hello world",
			},
			want: DeliveryPlan{
				ReportHash:      wantSlackAHash,
				Unchanged:       false,
				Deliver:         false,
				SkippedDelivery: true,
			},
		},
		{
			name: "proactive_run_on_none_also_sets_skipped_delivery_true",
			in: DeliveryInput{
				DestinationDigest: testDestNoneDigest,
				DestinationKind:   "none",
				Mode:              "proactive",
				Report:            "hello world",
			},
			want: DeliveryPlan{
				ReportHash:      wantNoneHash,
				Unchanged:       false,
				Deliver:         false,
				SkippedDelivery: true,
			},
		},
		{
			name: "report_write_error_neither_delivers_nor_marks_skipped",
			in: DeliveryInput{
				DestinationDigest: testDestSlackADigest,
				DestinationKind:   "slack",
				Mode:              "scheduled",
				Report:            "hello world",
				PrevReportHash:    strPtr(wantSlackAHash),
				ReportError:       true,
			},
			want: DeliveryPlan{
				ReportHash:      wantSlackAHash,
				Unchanged:       true,
				Deliver:         false,
				SkippedDelivery: false,
			},
		},
		{
			name: "other_destination_kind_preserves_host_unknown_destination_error",
			in: DeliveryInput{
				DestinationDigest: testDestSlackADigest,
				DestinationKind:   "other",
				Mode:              "directed",
				Report:            "hello world",
			},
			want: DeliveryPlan{
				ReportHash:      wantSlackAHash,
				Unchanged:       false,
				Deliver:         true,
				SkippedDelivery: false,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PlanDelivery(tc.in)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestPlanDeliveryRejectsInvalidInputs(t *testing.T) {
	badInputs := []DeliveryInput{
		{DestinationDigest: "short", DestinationKind: "none", Mode: "scheduled"},
		{DestinationDigest: strings.ToUpper(testDestNoneDigest), DestinationKind: "none", Mode: "scheduled"},
		{DestinationDigest: testDestNoneDigest, DestinationKind: "", Mode: "scheduled"},
		{DestinationDigest: testDestNoneDigest, DestinationKind: "https://secret.example/hook", Mode: "scheduled"},
		{DestinationDigest: testDestNoneDigest, DestinationKind: "none", Mode: "bogus"},
		{DestinationDigest: testDestNoneDigest, DestinationKind: "none", Mode: "scheduled", PrevReportHash: strPtr(strings.Repeat("a", MaxPrevReportHashBytes+1))},
		{DestinationDigest: testDestNoneDigest, DestinationKind: "none", Mode: "scheduled", Report: strings.Repeat("x", MaxDeliveryReportBytes+1)},
	}
	for i, in := range badInputs {
		if _, err := PlanDelivery(in); err == nil {
			t.Fatalf("case %d unexpectedly succeeded", i)
		}
	}
}
