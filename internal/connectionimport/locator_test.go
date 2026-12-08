package connectionimport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func scanWrite(t *testing.T, home, relative, body string) string {
	t.Helper()
	p := filepath.Join(home, relative)
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
	return p
}
func fixtureText(t *testing.T, name string) string {
	t.Helper()
	v, e := os.ReadFile(filepath.Join("testdata", name))
	if e != nil {
		t.Fatal(e)
	}
	return string(v)
}
func TestScannerRequiresCapturedHomeAndEmptyStatuses(t *testing.T) {
	if _, e := NewScanner(""); e == nil {
		t.Fatal("empty home must not discover ambient user home")
	}
	s, e := NewScanner(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	for _, src := range AllSources() {
		r := s.Scan(src)
		st := s.Status(src)
		if r.Source != src || r.Path != nil || len(r.Connections) != 0 || len(r.Warnings) != 0 || st.Present || st.Path != nil || st.Count != nil || st.Label == "" {
			t.Fatalf("absent status %#v / %#v", r, st)
		}
	}
}
func TestScannerFixedPathsPresentMalformedAndUTF8(t *testing.T) {
	h := t.TempDir()
	s, _ := NewScanner(h)
	p := scanWrite(t, h, "Library/Application Support/MySQL/Workbench/connections.xml", fixtureText(t, "workbench-connections.xml"))
	r := s.Scan(MysqlWorkbench)
	if r.Path == nil || *r.Path != p || len(r.Connections) != 2 {
		t.Fatalf("Workbench %#v", r)
	}
	p = scanWrite(t, h, "Library/Application Support/NoSQLBooster for MongoDB/app.json", "{bad")
	st := s.Status(Nosqlbooster)
	if !st.Present || st.Path == nil || *st.Path != p || st.Count == nil || *st.Count != 0 {
		t.Fatalf("malformed present %#v", st)
	}
	r = s.Scan(Nosqlbooster)
	if len(r.Warnings) == 0 {
		t.Fatal("source parser warnings lost")
	}
	if e := os.WriteFile(p, []byte{0xff}, 0600); e != nil {
		t.Fatal(e)
	}
	if r = s.Scan(Nosqlbooster); r.Path != nil {
		t.Fatalf("read_to_string invalid UTF8 must be absent %#v", r)
	}
}
func TestScannerDBeaverMergesWorkspacesAndProjectProfiles(t *testing.T) {
	h := t.TempDir()
	s, _ := NewScanner(h)
	raw := fixtureText(t, "dbeaver-data-sources.json")
	first := scanWrite(t, h, "Library/DBeaverData/workspace1/.dbeaver/data-sources.json", raw)
	scanWrite(t, h, "Library/DBeaverData/workspace6/General/.dbeaver/data-sources.json", raw)
	scanWrite(t, h, "Library/DBeaverData/notworkspace/.dbeaver/data-sources.json", `{"connections":{"x":{"name":"not discovered","provider":"mysql","configuration":{"host":"x"}}}}`)
	expected, w := ParseDBeaver(raw)
	r := s.Scan(Dbeaver)
	if r.Path == nil || *r.Path != first || len(r.Connections) != len(expected) || len(r.Warnings) != len(DedupeWarnings(w)) {
		t.Fatalf("merge %#v", r)
	}
	for _, c := range r.Connections {
		if c.Name == "not discovered" {
			t.Fatal("wrong workspace glob")
		}
	}
}
func TestScannerDataGripGlobalLocalAndProjectMerge(t *testing.T) {
	h := t.TempDir()
	s, _ := NewScanner(h)
	raw := fixtureText(t, "datagrip-data-sources.xml")
	local := fixtureText(t, "datagrip-local.xml")
	first := scanWrite(t, h, "Library/Application Support/JetBrains/DataGrip2024/options/dataSources.xml", raw)
	scanWrite(t, h, "Library/Application Support/JetBrains/DataGrip2024/options/dataSources.local.xml", local)
	scanWrite(t, h, "code/project/.idea/dataSources.xml", raw)
	scanWrite(t, h, "code/project/.idea/dataSources.local.xml", local)
	expected, w := ParseDataGrip(raw, ParseDataGripLocal(local))
	r := s.Scan(Datagrip)
	if r.Path == nil || *r.Path != first || len(r.Connections) != len(expected) || len(r.Warnings) != len(DedupeWarnings(w)) {
		t.Fatalf("DataGrip %#v", r)
	}
}
func TestScannerDataGripDepthSkipCapAndSymlinks(t *testing.T) {
	h := t.TempDir()
	s, _ := NewScanner(h)
	body := `<project><component><data-source name="fixture"><jdbc-url>jdbc:mysql://host/db</jdbc-url></data-source></component></project>`
	for _, skip := range []string{"Library", "node_modules", ".Trash", ".git", "target", ".cargo", "Music", "Movies", "Pictures", ".hidden"} {
		scanWrite(t, h, skip+"/.idea/dataSources.xml", body)
	}
	scanWrite(t, h, "a/b/c/d/e/.idea/dataSources.xml", body)
	scanWrite(t, h, "a/b/c/d/.idea/dataSources.xml", strings.Replace(body, "fixture", "depth4", 1))
	paths := s.ideaDataSources()
	if len(paths) != 1 || !strings.Contains(paths[0], "a/b/c/d/.idea/") {
		t.Fatalf("depth/skip %#v", paths)
	}
	external := t.TempDir()
	scanWrite(t, external, ".idea/dataSources.xml", body)
	if e := os.Symlink(external, filepath.Join(h, "linked")); e != nil {
		t.Fatal(e)
	}
	if len(s.ideaDataSources()) != 2 {
		t.Fatal("source follows stat directory symlinks without invented home boundary")
	}
	for i := 0; i < 60; i++ {
		scanWrite(t, h, filepath.Join("cap", string(rune('a'+i)), ".idea/dataSources.xml"), body)
	}
	if n := len(s.ideaDataSources()); n != 50 {
		t.Fatalf("source50cap got%d", n)
	}
}
