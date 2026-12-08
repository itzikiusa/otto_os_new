package runwithotto

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSourceParseSourceRefDetectsEachKind(t *testing.T) {
	cases := []struct {
		input string
		kind  SourceKind
		ref   string
		url   bool
	}{{"PROJ-123", SourceJira, "PROJ-123", false}, {"  AB12-7 ", SourceJira, "AB12-7", false}, {"https://github.com/acme/widgets/pull/42", SourceGithubPR, "acme/widgets#42", true}, {"https://github.com/acme/widgets/issues/9", SourceGithubIssue, "acme/widgets#9", true}, {"https://x.atlassian.net/wiki/spaces/ENG/pages/65540/Spec", SourceConfluence, "65540", true}, {"finding:01HF", SourceFinding, "01HF", false}, {"story:abc", SourceProductStory, "abc", false}, {"test:run1", SourceTest, "run1", false}, {"report:r9", SourceScheduledReport, "r9", false}}
	for _, c := range cases {
		got := ParseSourceRef(c.input)
		if got == nil || got.Kind != c.kind || got.Ref != c.ref || (got.URL != nil) != c.url {
			t.Fatal(c, got)
		}
	}
	for _, bad := range []string{"hello-world", "proj-1", "   ", "finding: ", "A-1-2", "1A-1"} {
		if got := ParseSourceRef(bad); got != nil {
			t.Fatal(bad, got)
		}
	}
	// The source is a permissive string detector, not a URL host authority check.
	got := ParseSourceRef("prefixgithub.com/o/r/pull/42more")
	if got == nil || got.Ref != "o/r#42" {
		t.Fatal(got)
	}
}
func TestSourceParseDecisionAcceptsSynonymsCaseInsensitively(t *testing.T) {
	for _, s := range []string{"approve", "Approved", "  yes ", "YES", "approved"} {
		if d := ParseDecision(s); d != DecisionApprove {
			t.Fatal(s, d)
		}
	}
	for _, s := range []string{"reject", "Rejected", " no ", "NO"} {
		if d := ParseDecision(s); d != DecisionReject {
			t.Fatal(s, d)
		}
	}
	for _, s := range []string{"maybe", "", "   ", "approve please", "0"} {
		if d := ParseDecision(s); d != "" {
			t.Fatal(s, d)
		}
	}
}
func TestSourceContextPacketIncludesGoalBodyAndCommitInstruction(t *testing.T) {
	run := Run{SourceKind: SourceFinding}
	resolved := ResolvedSource{Title: "Fix login", BodyMD: "the bug is here", Goal: "Fix the login bug"}
	url := "https://example.com/x"
	resolved.SourceURL = &url
	p := BuildPacket(run, resolved, RepoRef{Name: "widgets"})
	for _, want := range []string{"Fix the login bug", "the bug is here", "git commit", "Do NOT push", url} {
		if !strings.Contains(p.Prompt, want) {
			t.Fatal(want, p.Prompt)
		}
	}
	if !strings.Contains(p.Summary, "finding") {
		t.Fatal(p.Summary)
	}
	resolved.Goal = strings.Repeat("😀", 600)
	p = BuildPacket(run, resolved, RepoRef{})
	if len(p.Summary) != 2000 || !utf8.ValidString(p.Summary) {
		t.Fatal("summary UTF8 byte cap", len(p.Summary))
	}
}
func TestSourceDetermineSourceExplicitDetectionAndChannelFallback(t *testing.T) {
	kind := SourceFinding
	ref := " owned "
	url := "untouched"
	got, e := DetermineSource(LaunchRequest{SourceKind: &kind, SourceRef: &ref, URL: &url}, OriginUI, LaunchOrigin{})
	if e != nil || got.Kind != kind || got.Ref != "owned" || got.URL == nil || *got.URL != url {
		t.Fatal(got, e)
	}
	seed := "Do a useful change"
	thread := ""
	got, e = DetermineSource(LaunchRequest{SeedText: &seed}, OriginSlack, LaunchOrigin{Thread: &thread})
	if e != nil || got.Kind != SourceChannel || got.Ref != "thread:" {
		t.Fatal(got, e)
	}
	if _, e = DetermineSource(LaunchRequest{}, OriginUI, LaunchOrigin{}); e == nil {
		t.Fatal("missing source accepted")
	}
}
