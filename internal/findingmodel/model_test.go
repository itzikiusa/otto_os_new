package findingmodel

import (
	"encoding/json"
	"testing"
)

func TestSourceStatusMachineAllEdgesSeverityAndRanges(t *testing.T) {
	statuses := []FindingStatus{StatusOpen, StatusAccepted, StatusFalsePositive, StatusFixed, StatusVerified, StatusWaived}
	legal := map[[2]FindingStatus]bool{{StatusOpen, StatusAccepted}: true, {StatusOpen, StatusFalsePositive}: true, {StatusOpen, StatusWaived}: true, {StatusAccepted, StatusFixed}: true, {StatusAccepted, StatusVerified}: true, {StatusAccepted, StatusFalsePositive}: true, {StatusAccepted, StatusWaived}: true, {StatusAccepted, StatusOpen}: true, {StatusFixed, StatusVerified}: true, {StatusFixed, StatusFalsePositive}: true, {StatusFixed, StatusWaived}: true, {StatusFixed, StatusOpen}: true, {StatusVerified, StatusVerified}: true, {StatusVerified, StatusFalsePositive}: true, {StatusVerified, StatusOpen}: true, {StatusFalsePositive, StatusOpen}: true, {StatusWaived, StatusOpen}: true}
	for _, a := range statuses {
		if got, ok := ParseStatus(string(a)); !ok || got != a {
			t.Fatal(a)
		}
		for _, b := range statuses {
			if a.CanTransition(b) != legal[[2]FindingStatus{a, b}] {
				t.Fatal(a, b)
			}
		}
	}
	if _, ok := ParseStatus("garbage"); ok {
		t.Fatal("unknown status")
	}
	for raw, want := range map[string]FindingSeverity{"Blocker": SeverityCritical, "bug": SeverityHigh, "HIGH": SeverityHigh, "error": SeverityHigh, "major": SeverityHigh, " warning ": SeverityMedium, "warn": SeverityMedium, "minor": SeverityLow, "low": SeverityLow, "nit": SeverityInfo, "unknown": SeverityInfo} {
		if got := NormalizeSeverity(raw); got != want {
			t.Fatal(raw, got)
		}
	}
	start, end := uint32(12), uint32(7)
	a, b := NormalizeLineRange(&start, &end)
	if a == nil || *a != 12 || b != nil {
		t.Fatal(a, b)
	}
	a, b = NormalizeLineRange(nil, &end)
	if a != nil || b != nil {
		t.Fatal(a, b)
	}
	var status FindingStatus
	if json.Unmarshal([]byte(`"bogus"`), &status) == nil {
		t.Fatal("invalid status JSON accepted")
	}
}

func TestSourceEmptyCollectionsAndSeverityEnumWire(t *testing.T) {
	var severity FindingSeverity
	if json.Unmarshal([]byte(`"bogus"`), &severity) == nil {
		t.Fatal("unknown severity JSON accepted")
	}
	raw, err := json.Marshal(ReviewProofPackSummary{})
	if err != nil {
		t.Fatal(err)
	}
	var summary map[string]json.RawMessage
	_ = json.Unmarshal(raw, &summary)
	if string(summary["by_status"]) != "{}" || string(summary["by_severity"]) != "{}" {
		t.Fatal(string(raw))
	}
	raw, _ = json.Marshal(FindingDetail{})
	var detail map[string]json.RawMessage
	_ = json.Unmarshal(raw, &detail)
	if string(detail["events"]) != "[]" {
		t.Fatal(string(raw))
	}
	raw, _ = json.Marshal(ReviewProofPack{})
	var pack map[string]json.RawMessage
	_ = json.Unmarshal(raw, &pack)
	if string(pack["findings"]) != "[]" || string(pack["repo_rules"]) != "[]" {
		t.Fatal(string(raw))
	}
}
