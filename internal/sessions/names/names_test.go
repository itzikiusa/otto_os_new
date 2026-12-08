package names

import (
	"reflect"
	"strings"
	"testing"
)

func used(v ...string) map[string]struct{} {
	m := map[string]struct{}{}
	for _, s := range v {
		m[strings.ToLower(s)] = struct{}{}
	}
	return m
}
func TestSourceBuiltins(t *testing.T) {
	a := AllocateBuiltin("footballers", used())
	if a == nil || a.Title == "" || a.Handle != a.Title {
		t.Fatal(a)
	}
	b := AllocateBuiltin("footballers", used(a.Title))
	if b == nil || strings.EqualFold(a.Title, b.Title) {
		t.Fatal(a, b)
	}
	for _, i := range BuiltinThemeInfos() {
		if i.Capacity < 10000 {
			t.Fatal(i)
		}
	}
	u := used()
	for i := 0; i < 500; i++ {
		a := AllocateBuiltin("footballers", u)
		if a == nil {
			t.Fatal(i)
		}
		if _, ok := u[strings.ToLower(a.Title)]; ok {
			t.Fatal("repeat", a)
		}
		u[strings.ToLower(a.Title)] = struct{}{}
	}
	if AllocateBuiltin("nope", u) != nil || IsBuiltin("Footballers") {
		t.Fatal("unknown builtin")
	}
	infos := BuiltinThemeInfos()
	if len(infos) != 8 || infos[0].ID != "footballers" || infos[7].ID != "f1_drivers" {
		t.Fatal(infos)
	}
	infos[0].Sample[0] = "corrupt"
	if BuiltinThemeInfos()[0].Sample[0] == "corrupt" {
		t.Fatal("shared sample")
	}
}
func TestSourceCustomRecyclesThenSuffixes(t *testing.T) {
	for _, tc := range []struct {
		names         []string
		used          []string
		title, handle string
	}{{[]string{"Dad", "Mom"}, nil, "Dad", "Dad"}, {[]string{"Dad", "Mom"}, []string{"Dad"}, "Mom", "Mom"}, {[]string{"Dad", "Mom"}, []string{"Dad", "Mom"}, "Dad #2", "Dad"}, {[]string{"Dad", "Mom"}, []string{"Dad", "Mom", "Dad #2"}, "Mom #2", "Mom"}, {nil, nil, "Agent #2", "Agent"}, {[]string{"\u0085", " Dad ", "Dad"}, []string{"DAD"}, "Dad #2", "Dad"}} {
		a := AllocateCustom(tc.names, used(tc.used...))
		if a.Title != tc.title || a.Handle != tc.handle || a.Full != a.Title {
			t.Fatal(tc, a)
		}
	}
}
func TestSourceResolveAddress(t *testing.T) {
	s := []Addressable{{"1", "Ronaldo", "Ronaldo", "Cristiano Ronaldo"}, {"2", "Messi", "Messi", "Lionel Messi"}, {"3", "Ferreira", "Diego Ferreira", "Diego Ferreira"}, {"4", "Mbappe", "Mbappe", "Kylian Mbappé"}}
	for _, tc := range []struct {
		text    string
		targets []string
		rest    string
		b       bool
	}{{"ronaldo: do X", []string{"1"}, "do X", false}, {"ronaldo should do X", []string{"1"}, "should do X", false}, {"ronaldo, messi: ship it", []string{"1", "2"}, "ship it", false}, {"diego do it", []string{"3"}, "do it", false}, {"all: stand down", []string{"1", "2", "3", "4"}, "stand down", true}, {"build the feature please", []string{}, "build the feature please", false}, {"mbappé: go", []string{"4"}, "go", false}, {" @ronaldo and messi : go  now", []string{"1", "2"}, "go  now", false}, {"ronaldo ronaldo: go", []string{"1"}, "ronaldo: go", false}, {"   ", []string{}, "   ", false}, {"MBAPPÉ: go", []string{}, "MBAPPÉ: go", false}} {
		a := ResolveAddress(tc.text, s)
		if !reflect.DeepEqual(a.Targets, tc.targets) || a.Text != tc.rest || a.Broadcast != tc.b {
			t.Fatalf("%q %#v want %#v", tc.text, a, tc)
		}
	}
}
func TestSourceParserAndBuiltinTailFallback(t *testing.T) {
	x := parseThemeFile("ignored\n## head\n Bad| \n A | A Full \n#comment\n## first\nOne\nTwo\n## last\nLast\n## other\nignored")
	if len(x.head) != 1 || len(x.firsts) != 2 || len(x.lasts) != 1 {
		t.Fatal(x)
	}
	x.id = "fixture"
	a := x.allocate(used("A"))
	if a.Title != "One Last" || a.Handle != "Last" {
		t.Fatal(a)
	}
	a = x.allocate(used("A", "One Last", "Two Last"))
	if a.Title != "A #2" {
		t.Fatal(a)
	}
}

func TestUnicodeSourceLowerAndAddressQuirks(t *testing.T) {
	if Lower("ΟΣ İ") != "ος i\u0307" {
		t.Fatal(Lower("ΟΣ İ"))
	}
	a := AllocateCustom([]string{"ΟΣ", "İ"}, map[string]struct{}{"ος": {}, "i\u0307": {}})
	if a.Title != "ΟΣ #2" {
		t.Fatal(a)
	}
	s := []Addressable{{"1", "Ronaldo", "Ronaldo", "Cristiano Ronaldo"}, {"2", "ronaldo", "other", "Other"}}
	for _, tc := range []struct {
		text, rest string
		ids        []string
	}{{"@@ronaldo;;; go", "go", []string{"1", "2"}}, {"ronaldo and unknown go", "unknown go", []string{"1", "2"}}, {"ronaldo :  go", "go", []string{"1", "2"}}, {"ronaldo: Messi go", "Messi go", []string{"1", "2"}}} {
		a := ResolveAddress(tc.text, s)
		if a.Text != tc.rest || !reflect.DeepEqual(a.Targets, tc.ids) {
			t.Fatal(tc, a)
		}
	}
}

func TestSourceSectionMarkersOnlyFoldASCII(t *testing.T) {
	x := parseThemeFile("## firſt\nMustNotBecomeFirst\n## last\nLast\n## first\nFirst\n")
	if !reflect.DeepEqual(x.firsts, []string{"First"}) {
		t.Fatal(x.firsts)
	}
}
