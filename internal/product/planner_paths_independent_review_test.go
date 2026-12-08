package product

import (
	"otto/internal/swarmrepo"
	"testing"
)

func TestIndependentPlannerPathsCaptureSourcePresenceUTF8AndNoAmbientFallback(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want *string
	}{
		{"absent", map[string]string{}, nil},
		{"empty HOME wins", map[string]string{"HOME": "", "USERPROFILE": "/profile"}, strIndependent("")},
		{"HOME wins", map[string]string{"HOME": "/raw/home/../chosen", "USERPROFILE": "/profile"}, strIndependent("/raw/home/../chosen")},
		{"invalid HOME uses USERPROFILE", map[string]string{"HOME": "/raw/\xff", "USERPROFILE": "/profile"}, strIndependent("/profile")},
		{"invalid HOME uses empty USERPROFILE", map[string]string{"HOME": "\xe2\x82", "USERPROFILE": ""}, strIndependent("")},
		{"invalid both absent", map[string]string{"HOME": "\xff", "USERPROFILE": "\xfe"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lookup := func(key string) (string, bool) { v, ok := tc.env[key]; return v, ok }
			rawTemp := "/raw/temp/\xe2\x82"
			paths := CapturePlannerPaths(lookup, rawTemp)
			if (paths.Home == nil) != (tc.want == nil) || (paths.Home != nil && *paths.Home != *tc.want) || paths.TempDir != rawTemp {
				t.Fatalf("capture got%+v wantHome%v rawTemp%x", paths, tc.want, []byte(rawTemp))
			}
			_, _, base, _ := taskSeederFixture(t)
			o := base.options
			o.PlannerPaths = &paths
			s, e := NewTaskSeeder(o)
			if e != nil {
				t.Fatal(e)
			}
			if paths.Home != nil {
				*paths.Home = "mutatedafterconstruct"
			}
			paths.TempDir = "mutatedtemp"
			wantTilde := "~"
			wantChild := "~/alias/../child"
			if tc.want != nil {
				wantTilde = *tc.want
				wantChild = *tc.want + "/alias/../child"
			}
			if s.ExpandPath("~") != wantTilde || s.ExpandPath("~/alias/../child") != wantChild || s.ExpandPath("~other/x") != "~other/x" {
				t.Fatal("source tilde expansion/captured copy", s.ExpandPath("~"), s.ExpandPath("~/alias/../child"))
			}
			if got := s.PlannerCWD(swarmrepo.SwarmProject{}); got != "/raw/temp/�" {
				t.Fatalf("source temp lossy consumer got%q", got)
			}
			empty := ""
			if got := s.PlannerCWD(swarmrepo.SwarmProject{RepoPath: &empty}); got != "" {
				t.Fatal("presentempty repo became fallback", got)
			}
			alias := "/raw/alias/../repo"
			if got := s.PlannerCWD(swarmrepo.SwarmProject{RepoPath: &alias}); got != alias {
				t.Fatal("explicit repo cleaned", got)
			}
		})
	}
	paths := CapturePlannerPaths(nil, "")
	if paths.Home != nil || paths.TempDir != "" {
		t.Fatal("nil lookup read ambient environment", paths)
	}
}
func strIndependent(v string) *string { return &v }
