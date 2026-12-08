// Package okf evaluates deterministic conformance rules on already indexed notes.
package okf

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

type Row struct {
	Path            string `json:"path"`
	Type            string `json:"okf_type"`
	FrontmatterJSON string `json:"frontmatter_json"`
	HeadingsJSON    string `json:"headings_json"`
	Reserved        bool   `json:"reserved"`
	HasFrontmatter  bool   `json:"has_frontmatter"`
	ParseError      bool   `json:"parse_error"`
}

type Finding struct {
	Rule    string `json:"rule"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

type Batch struct {
	Errors    []Finding `json:"errors"`
	Warnings  []Finding `json:"warnings"`
	NoteDirs  []string  `json:"note_dirs"`
	IndexDirs []string  `json:"index_dirs"`
}

func Validate(rows []Row) Batch {
	batch := Batch{Errors: []Finding{}, Warnings: []Finding{}}
	noteDirs := make(map[string]struct{})
	indexDirs := make(map[string]struct{})
	for _, row := range rows {
		dir := ""
		base := row.Path
		if i := strings.LastIndexByte(row.Path, '/'); i >= 0 {
			dir, base = row.Path[:i], row.Path[i+1:]
		}
		if row.Reserved {
			if asciiLower(base) == "index.md" {
				indexDirs[dir] = struct{}{}
				if row.HasFrontmatter {
					fm := frontmatter(row.FrontmatterJSON)
					_, hasVersion := fm["okf_version"]
					rootIndex := dir == "" && !strings.Contains(row.Path, "/")
					onlyVersion := fm != nil && (len(fm) == 0 || (len(fm) == 1 && hasVersion))
					if !rootIndex {
						batch.addError("E3", row.Path, "index.md must not have frontmatter")
					} else if !onlyVersion || row.ParseError {
						batch.addError("E3", row.Path, "root index.md frontmatter may only carry okf_version")
					}
				}
			} else {
				if row.HasFrontmatter {
					batch.addError("E3", row.Path, "log.md must not have frontmatter")
				}
				for _, heading := range logHeadings(row.HeadingsJSON) {
					if !isDateShape(heading) {
						batch.addWarning("W5", row.Path, fmt.Sprintf("log heading `## %s` is not an ISO date (YYYY-MM-DD)", heading))
					}
				}
			}
			continue
		}
		noteDirs[dir] = struct{}{}
		batch.validateNote(row)
	}
	batch.NoteDirs = slices.Sorted(maps.Keys(noteDirs))
	batch.IndexDirs = slices.Sorted(maps.Keys(indexDirs))
	if batch.NoteDirs == nil {
		batch.NoteDirs = []string{}
	}
	if batch.IndexDirs == nil {
		batch.IndexDirs = []string{}
	}
	return batch
}

func (b *Batch) validateNote(row Row) {
	if !row.HasFrontmatter {
		b.addError("E1", row.Path, "missing YAML frontmatter block")
		return
	}
	if row.ParseError {
		b.addError("E1", row.Path, "frontmatter is not parseable YAML")
		return
	}
	if !nonempty(row.Type) {
		b.addError("E2", row.Path, "missing required frontmatter field `type`")
	}
	fm := frontmatter(row.FrontmatterJSON)
	if !nonempty(fm["title"]) || !nonempty(fm["description"]) {
		b.addWarning("W1", row.Path, "missing recommended `title` and/or `description`")
	}
	changedAt := fm["timestamp"]
	if generated, exists := fm["generated"]; exists {
		changedAt = mapping(generated)["at"]
	}
	if !nonempty(changedAt) {
		b.addWarning("W3", row.Path, "missing `generated.at` (or legacy `timestamp`) for the last content change")
	}
	b.validateOptional(row.Path, fm)
}

func (b *Batch) validateOptional(path string, fm map[string]any) {
	if value, exists := fm["generated"]; exists && !validEvent(value) {
		b.addWarning("W6", path, "`generated` should carry nonempty `by` and an offset-bearing ISO datetime `at`")
	}
	if value, exists := fm["verified"]; exists && !validVerification(value) {
		b.addWarning("W6", path, "`verified` should be a {by, at} mapping or list of verification mappings")
	}
	if value, exists := fm["sources"]; exists && !validSources(value) {
		b.addWarning("W6", path, "`sources` should be a list of mappings with a nonempty `resource` (path, URI or scope descriptor)")
	}
	if value, exists := fm["status"]; exists && value != "draft" && value != "stable" && value != "deprecated" {
		b.addWarning("W6", path, "recommended lifecycle `status` values are draft, stable or deprecated")
	}
	if value, exists := fm["stale_after"]; exists && !validDatetime(value) {
		b.addWarning("W6", path, "`stale_after` should be an absolute ISO datetime with a UTC offset")
	}
}

func (b *Batch) addError(rule, path, message string) {
	b.Errors = append(b.Errors, Finding{rule, path, message})
}

func (b *Batch) addWarning(rule, path, message string) {
	b.Warnings = append(b.Warnings, Finding{rule, path, message})
}

func frontmatter(raw string) map[string]any {
	var result map[string]any
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if !json.Valid([]byte(raw)) || decoder.Decode(&result) != nil {
		return nil
	}
	return result
}

func nonempty(value any) bool {
	text, ok := value.(string)
	return ok && strings.TrimSpace(text) != ""
}

func mapping(value any) map[string]any {
	object, _ := value.(map[string]any)
	return object
}

func validEvent(value any) bool {
	event := mapping(value)
	return nonempty(event["by"]) && validDatetime(event["at"])
}

func validVerification(value any) bool {
	if events, ok := value.([]any); ok {
		for _, event := range events {
			if !validEvent(event) {
				return false
			}
		}
		return true
	}
	return validEvent(value)
}

func validSources(value any) bool {
	sources, ok := value.([]any)
	if !ok {
		return false
	}
	for _, source := range sources {
		if !nonempty(mapping(source)["resource"]) {
			return false
		}
	}
	return true
}

func logHeadings(raw string) []string {
	var headings []struct {
		Level *uint8  `json:"level"`
		Text  *string `json:"text"`
		Line  *uint32 `json:"line"`
	}
	if json.Unmarshal([]byte(raw), &headings) != nil {
		return nil
	}
	var dates []string
	for _, heading := range headings {
		if heading.Level == nil || heading.Text == nil || heading.Line == nil {
			return nil
		}
		if *heading.Level == 2 {
			dates = append(dates, strings.TrimSpace(*heading.Text))
		}
	}
	return dates
}

func asciiLower(value string) string {
	return strings.Map(func(ch rune) rune {
		if ch >= 'A' && ch <= 'Z' {
			return ch + ('a' - 'A')
		}
		return ch
	}, value)
}

func digits(value string) int {
	result := 0
	for i := range len(value) {
		if value[i] < '0' || value[i] > '9' {
			return -1
		}
		result = result*10 + int(value[i]-'0')
	}
	return result
}

func isDateShape(date string) bool {
	return len(date) == 10 && date[4] == '-' && date[7] == '-' &&
		digits(date[:4]) >= 0 && digits(date[5:7]) >= 0 && digits(date[8:10]) >= 0
}

func validDatetime(value any) bool {
	text, ok := value.(string)
	if !ok || len(text) < 20 || !isDateShape(text[:10]) ||
		!strings.ContainsRune("tT ", rune(text[10])) || text[13] != ':' || text[16] != ':' {
		return false
	}
	year, month, day := digits(text[:4]), digits(text[5:7]), digits(text[8:10])
	if date := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC); date.Day() != day || int(date.Month()) != month {
		return false
	}
	h, m, s := digits(text[11:13]), digits(text[14:16]), digits(text[17:19])
	if h < 0 || h > 23 || m < 0 || m > 59 || s < 0 || s > 60 {
		return false
	}
	zone := text[19:]
	if zone[0] == '.' {
		i := 1
		for i < len(zone) && zone[i] >= '0' && zone[i] <= '9' {
			i++
		}
		if i == 1 {
			return false
		}
		zone = zone[i:]
	}
	if zone == "z" || zone == "Z" {
		return true
	}
	sign := strings.IndexAny(zone, "+-−")
	if sign != 0 {
		return false
	}
	if strings.HasPrefix(zone, "−") {
		zone = zone[len("−"):]
	} else {
		zone = zone[1:]
	}
	if len(zone) != 5 || zone[2] != ':' {
		return false
	}
	h, m = digits(zone[:2]), digits(zone[3:])
	return h >= 0 && h <= 23 && m >= 0 && m <= 59
}
