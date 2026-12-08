package connectionimport

import (
	"errors"
	"os"
	"sort"
	"strings"
	"unicode/utf8"
)

type SourceStatus struct {
	Source  ImportSource `json:"source"`
	Label   string       `json:"label"`
	Present bool         `json:"present"`
	Path    *string      `json:"path"`
	Count   *int         `json:"count"`
}
type ImportScanResult struct {
	Source      ImportSource       `json:"source"`
	Path        *string            `json:"path"`
	Connections []ParsedConnection `json:"connections"`
	Warnings    []string           `json:"warnings"`
}
type Scanner struct{ home string }

func NewScanner(home string) (*Scanner, error) {
	if home == "" {
		return nil, errors.New("connection discovery requires captured HOME")
	}
	return &Scanner{home: home}, nil
}
func AllSources() []ImportSource {
	return []ImportSource{MysqlWorkbench, Dbeaver, Datagrip, Nosqlbooster}
}
func (s ImportSource) Label() string {
	switch s {
	case MysqlWorkbench:
		return "MySQL Workbench"
	case Dbeaver:
		return "DBeaver"
	case Datagrip:
		return "DataGrip"
	case Nosqlbooster:
		return "NoSQLBooster"
	}
	return ""
}

// appendPath preserves captured-home symlink/.. semantics, like PathBuf::join.
func appendPath(root, child string) string {
	if strings.HasSuffix(root, "/") {
		return root + child
	}
	return root + "/" + child
}
func readText(path string) (string, bool) {
	raw, e := os.ReadFile(path)
	return string(raw), e == nil && utf8.Valid(raw)
}
func directory(path string) bool   { st, e := os.Stat(path); return e == nil && st.IsDir() }
func regularFile(path string) bool { st, e := os.Stat(path); return e == nil && st.Mode().IsRegular() }

// Rust read_dir order is the underlying filesystem order, not lexical sorting.
func directoryEntries(path string) []os.DirEntry {
	f, e := os.Open(path)
	if e != nil {
		return nil
	}
	defer f.Close()
	entries, _ := f.ReadDir(-1)
	return entries
}
func globDirs(base, prefix string) []string {
	out := []string{}
	for _, e := range directoryEntries(base) {
		if utf8.ValidString(e.Name()) && strings.HasPrefix(e.Name(), prefix) {
			p := appendPath(base, e.Name())
			if directory(p) {
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}
func emptyScan(src ImportSource) ImportScanResult {
	return ImportScanResult{Source: src, Connections: []ParsedConnection{}, Warnings: []string{}}
}
func (s *Scanner) Scan(src ImportSource) ImportScanResult {
	r := emptyScan(src)
	add := func(path string, parse func(string) ([]ParsedConnection, []string)) {
		raw, ok := readText(path)
		if !ok {
			return
		}
		if r.Path == nil {
			p := path
			r.Path = &p
		}
		c, w := parse(raw)
		r.Connections = append(r.Connections, c...)
		r.Warnings = append(r.Warnings, w...)
	}
	switch src {
	case MysqlWorkbench:
		add(appendPath(s.home, "Library/Application Support/MySQL/Workbench/connections.xml"), ParseMySQLWorkbench)
	case Nosqlbooster:
		add(appendPath(s.home, "Library/Application Support/NoSQLBooster for MongoDB/app.json"), ParseNoSQLBooster)
	case Dbeaver:
		for _, ws := range globDirs(appendPath(s.home, "Library/DBeaverData"), "workspace") {
			add(appendPath(ws, ".dbeaver/data-sources.json"), ParseDBeaver)
			for _, e := range directoryEntries(ws) {
				p := appendPath(ws, e.Name())
				if directory(p) {
					add(appendPath(p, ".dbeaver/data-sources.json"), ParseDBeaver)
				}
			}
		}
	case Datagrip:
		addGrip := func(path, local string) {
			raw, ok := readText(local)
			localData := DataGripLocal{}
			if ok {
				localData = ParseDataGripLocal(raw)
			}
			add(path, func(content string) ([]ParsedConnection, []string) { return ParseDataGrip(content, localData) })
		}
		for _, ide := range globDirs(appendPath(s.home, "Library/Application Support/JetBrains"), "DataGrip") {
			addGrip(appendPath(ide, "options/dataSources.xml"), appendPath(ide, "options/dataSources.local.xml"))
		}
		for _, path := range s.ideaDataSources() {
			addGrip(path, strings.TrimSuffix(path, "dataSources.xml")+"dataSources.local.xml")
		}
	}
	if src == Dbeaver || src == Datagrip {
		r.Connections = Dedupe(r.Connections)
		r.Warnings = DedupeWarnings(r.Warnings)
	}
	return r
}
func (s *Scanner) Status(src ImportSource) SourceStatus {
	r := s.Scan(src)
	st := SourceStatus{Source: src, Label: src.Label(), Present: r.Path != nil, Path: r.Path}
	if st.Present {
		n := len(r.Connections)
		st.Count = &n
	}
	return st
}
func (s *Scanner) ideaDataSources() []string {
	type node struct {
		path  string
		depth int
	}
	queue := []node{{s.home, 0}}
	found := []string{}
	skip := map[string]bool{"Library": true, "node_modules": true, ".Trash": true, ".git": true, "target": true, ".cargo": true, "Music": true, "Movies": true, "Pictures": true}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		if len(found) >= 50 || n.depth > 4 {
			continue
		}
		for _, e := range directoryEntries(n.path) {
			name := e.Name()
			if !utf8.ValidString(name) {
				continue
			}
			p := appendPath(n.path, name)
			if !directory(p) {
				continue
			}
			if name == ".idea" {
				xml := appendPath(p, "dataSources.xml")
				if regularFile(xml) {
					found = append(found, xml)
					if len(found) >= 50 {
						return found
					}
				}
				continue
			}
			if skip[name] || strings.HasPrefix(name, ".") {
				continue
			}
			queue = append(queue, node{p, n.depth + 1})
		}
	}
	return found
}
