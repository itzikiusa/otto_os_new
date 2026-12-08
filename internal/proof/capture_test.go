package proof

import (
	"context"
	"strings"
	"testing"
)

func TestCapturedAPIDBAndKafkaEvidenceUsesRealRowsAndSourceStatuses(t *testing.T) {
	s, _, _ := proofFixture(t)
	ctx := context.Background()
	p, e := s.Gate(ctx, WorkItemManual, "capture", "ws", "capture", "u")
	if e != nil {
		t.Fatal(e)
	}
	api, e := s.AttachAPIEvidence(ctx, p, APIEvidenceRequest{Title: "HTTP", Method: "get", URL: "http://synthetic.invalid/private", Status: 200, Request: stringPtr("Authorization: Bearer abcdefghijklmnopqrstuvwxyz0123456789")}, "u")
	if e != nil || api.Status != ArtifactPassed || api.ContentRef == nil || !strings.HasPrefix(*api.ContentRef, "GET http://synthetic.invalid/private\nstatus: 200") || strings.Contains(*api.ContentRef, "abcdefghijklmnopqrstuvwxyz") {
		t.Fatal("captured API status/redaction failed", e)
	}
	db, e := s.AttachDBEvidence(ctx, p, DBEvidenceRequest{Title: "query", Engine: stringPtr("sqlite"), Query: stringPtr("select 1"), Sample: stringPtr("1"), Error: stringPtr("")}, "u")
	if e != nil || db.Status != ArtifactFailed {
		t.Fatal("Some empty DB error was not failed", e)
	}
	for _, tc := range []struct {
		count   *uint64
		failure *string
		status  ArtifactStatus
	}{{nil, nil, ArtifactInfo}, {u64ptr(1), nil, ArtifactPassed}, {u64ptr(1), stringPtr("read failed"), ArtifactFailed}} {
		a, e := s.AttachKafkaEvidence(ctx, p, KafkaEvidenceRequest{Title: "topic", Topic: "synthetic", MessageCount: tc.count, Error: tc.failure}, "u")
		if e != nil || a.Status != tc.status {
			t.Fatal("source Kafka zero/error status", a.Status, e)
		}
	}
	arts, e := s.Repository().ListArtifacts(ctx, p.ID)
	if e != nil || len(arts) != 5 {
		t.Fatal("capture did not append actual evidence", len(arts), e)
	}
	ci := CISummary{State: "running", Total: 2, Passed: 1}
	if e = s.RecordCIArtifact(ctx, p, ci); e != nil {
		t.Fatal(e)
	}
	ci.State = "success"
	ci.Passed = 2
	if e = s.RecordCIArtifact(ctx, p, ci); e != nil {
		t.Fatal(e)
	}
	arts, e = s.Repository().ListArtifacts(ctx, p.ID)
	if e != nil || len(arts) != 6 {
		t.Fatal("CI rerun duplicated instead of replacing", len(arts), e)
	}
}
func TestManualContentURLPrecedenceAndNoReferenceHash(t *testing.T) {
	s, _, _ := proofFixture(t)
	ctx := context.Background()
	p, e := s.Gate(ctx, WorkItemManual, "refs", "ws", "refs", "u")
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.AddContentArtifact(ctx, p, ArtifactLog, "url", stringPtr("ignored"), stringPtr("https://synthetic.invalid/result"), ArtifactInfo, nil, "u")
	if e != nil || a.ContentRef == nil || *a.ContentRef != "https://synthetic.invalid/result" || a.ContentSHA256 != nil {
		t.Fatal("source URL precedence/hash", a, e)
	}
	empty, e := s.AddContentArtifact(ctx, p, ArtifactLog, "none", nil, nil, ArtifactInfo, nil, "u")
	if e != nil || empty.ContentRef != nil || empty.ContentSHA256 != nil {
		t.Fatal(empty, e)
	}
}
func u64ptr(n uint64) *uint64 { return &n }
