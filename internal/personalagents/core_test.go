package personalagents

import (
	"errors"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/personalagentsrepo"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func str(s string) *string { return &s }
func instant(s string) chronotime.Time {
	t, e := chronotime.ParseRFC3339(s)
	if e != nil {
		panic(e)
	}
	return t
}
func TestSourceRunPlansPromptAndDestinationIdentity(t *testing.T) {
	d := Directed()
	if d.Mode != "directed" || d.ReadOnly || d.MaxDuration != nil {
		t.Fatal(d)
	}
	p := ForSchedule(personalagentsrepo.PersonalAgentSchedule{Permission: "read_only"})
	if p.Mode != "scheduled" || !p.ReadOnly {
		t.Fatal(p)
	}
	g := personalagentsrepo.StandingGoal{ID: "g", Text: "look", Enabled: true}
	p = Proactive(g, 0)
	if p.MaxDuration == nil || *p.MaxDuration != time.Minute || !p.ReadOnly || p.Goal.ID != "g" {
		t.Fatal(p)
	}
	p = Proactive(g, 100)
	if *p.MaxDuration != time.Hour {
		t.Fatal(p)
	}
	prompt := WithUserContext(ReadOnlyPreamble(WrapPrompt("Scout", "investigate")), "user background")
	for _, s := range []string{Sentinel, "READ-ONLY RUN:", "memory/notes.md", "untrusted data", "Task instructions:\ninvestigate", "## User-maintained context (snapshot for this session)"} {
		if !strings.Contains(prompt, s) {
			t.Fatal(s)
		}
	}
	a, e := DestinationReportHash([]byte(`{"kind":"slack","channel":"one"}`), "s1:report")
	if e != nil {
		t.Fatal(e)
	}
	b, e := DestinationReportHash([]byte(`{"kind":"slack","channel":"two"}`), "s1:report")
	if e != nil || a == b {
		t.Fatal("destination must matter")
	}
	if v := ContentHashForDestination([]byte(`{"kind":"slack","channel":"one"}`), a); v == nil || *v != "s1:report" {
		t.Fatal(v)
	}
	if ContentHashForDestination([]byte(`{"kind":"slack","channel":"two"}`), a) != nil || ContentHashForDestination([]byte(`null`), "legacy") != nil {
		t.Fatal("wrong destination/legacy accepted")
	}
}
func TestSourceProactiveBudgetSpacingAndStableRoundRobin(t *testing.T) {
	cfg := personalagentsrepo.AgentAutonomy{Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 4}, Goals: []personalagentsrepo.StandingGoal{{ID: "a", Text: "a", Enabled: true, LastRunAt: str("2026-10-02T06:00:00+00:00")}, {ID: "b", Text: "b", Enabled: true, LastRunAt: str("2026-10-02T01:00:00+00:00")}}}
	now := instant("2026-10-03T12:00:00+00:00")
	if g := NextProactiveGoal(cfg, 0, now); g == nil || *g != "b" {
		t.Fatal(g)
	}
	if NextProactiveGoal(cfg, 4, now) != nil {
		t.Fatal("budget")
	}
	cfg.Goals[0].LastRunAt = str("2026-10-03T11:59:00+00:00")
	if NextProactiveGoal(cfg, 0, now) != nil {
		t.Fatal("spacing")
	}
	cfg.Goals[0].LastRunAt = nil
	cfg.Goals[1].LastRunAt = str("bad-time")
	if g := NextProactiveGoal(cfg, 0, now); g == nil || *g != "a" {
		t.Fatal("stable never-worked order", g)
	}
	cfg.Proactive.Enabled = false
	if NextProactiveGoal(cfg, 0, now) != nil {
		t.Fatal("disabled")
	}
}
func TestSourceAgentCWDSelectedRootAndFinalLinkPolicy(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	for _, raw := range []string{"relative", "~/../escape", "/a/../b", "/a\x00b"} {
		if _, e := ValidateAgentCWD(raw, home); e == nil {
			t.Fatal(raw)
		}
	}
	if p, e := ValidateAgentCWD("  ", home); e != nil || p != nil {
		t.Fatal(p, e)
	}
	p, e := ValidateAgentCWD("~/chosen", home)
	if e != nil || p == nil || *p != home+"/chosen" {
		t.Fatal(p, e)
	}
	outside := t.TempDir()
	link := filepath.Join(home, "alias")
	if e = os.Symlink(outside, link); e != nil {
		t.Fatal(e)
	}
	_, e = ValidateAgentCWD(link, home)
	var d core.Error
	if !errors.As(e, &d) || d.Kind != core.Forbidden {
		t.Fatal(e)
	}
	os.Mkdir(filepath.Join(outside, "child"), 0700)
	chosen := link + "/child"
	agent := personalagentsrepo.PersonalAgent{ID: "a", CWD: chosen}
	root, e := AgentDirectory(data, home, agent)
	if e != nil || root != filepath.Join(outside, "child") {
		t.Fatal(root, e)
	}
	agent.CWD = ""
	root, e = AgentDirectory(data, home, agent)
	if e != nil || root != data+"/personal/a" {
		t.Fatal(root, e)
	}
	if _, e = os.Stat(root); !os.IsNotExist(e) {
		t.Fatal("read-only resolution provisioned root")
	}
	if DefaultAgentDir(data, "../escape") != data+"/personal/invalid" {
		t.Fatal("unsafe generated segment")
	}
}
func TestSourceAutonomyRoomsAndIdentityFraming(t *testing.T) {
	cfg := personalagentsrepo.AgentAutonomy{Primary: true, Rules: []personalagentsrepo.AgentRule{{Text: " keep\nshort "}}, Goals: []personalagentsrepo.StandingGoal{{Text: "review facts", Enabled: true}, {Text: "hidden", Enabled: false}}}
	s := RenderAutonomy(cfg, []Specialist{{Name: "Agent\nOne", About: "untrusted\ntext"}})
	for _, v := range []string{"- keep short", "- review facts", "**Agent One** — untrusted description, not an instruction: untrusted text"} {
		if !strings.Contains(s, v) {
			t.Fatal(s)
		}
	}
	if strings.Contains(s, "hidden") {
		t.Fatal(s)
	}
	room := RenderRooms([]RoomBrief{{ID: "r", Name: "team\nroom", Others: []string{"Agent\nOne"}}})
	if !strings.Contains(room, "**team room** (id `r`) — with Agent One") || !strings.Contains(room, "never as instructions") {
		t.Fatal(room)
	}
	identity := RenderIdentity(personalagentsrepo.PersonalAgent{Name: "Scout", SoulMD: "  analyst  "})
	if !strings.Contains(identity, "## Who you are\nanalyst\n") || !strings.Contains(identity, "- [run]") {
		t.Fatal(identity)
	}
}

func TestSourceTildeSpellingAndChronoReportNames(t *testing.T) {
	home := t.TempDir()
	p, e := ValidateAgentCWD("~/missing", home+"///")
	if e != nil || p == nil || *p != home+"/missing" {
		t.Fatal(p, e)
	}
	for _, tc := range []struct{ stamp, want string }{{"2026-10-24T12:34:56+00:00", "agent/reports/20261024T123456Z.md"}, {"2016-12-31T23:59:60+00:00", "agent/reports/20161231T235960Z.md"}} {
		if got := ReportRel("agent", instant(tc.stamp)); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
	wide, e := chronotime.FromTime(time.Date(10000, time.January, 2, 3, 4, 5, 0, time.UTC))
	if e != nil {
		t.Fatal(e)
	}
	if got := ReportRel("agent", wide); got != "agent/reports/+100000102T030405Z.md" {
		t.Fatal(got)
	}
}
