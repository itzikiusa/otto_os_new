package skillstatic

import (
	"fmt"
	"math"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"otto/internal/skillmodel"
	"sort"
	"strings"
	"unicode/utf8"
)

var genericTerms = []string{"helps with", "help with", "useful for", "does things", "various tasks", "anything", "everything", "all tasks", "general purpose"}
var riskyTerms = []string{"rm -rf", "delete all", "chmod 777", "sudo ", "eval $", "exec(", "subprocess.", "os.system"}

// Review preserves the source's synchronous, best-effort filesystem reads and
// absent-file findings. It never launches scripts or follows directory symlinks.
func Review(dir string) skillmodel.SkillStaticReport {
	findings := []skillmodel.SkillFinding{}
	scores := []skillmodel.SkillScoreRow{}
	add := func(code, evidence, fix string) {
		v := templates[code]
		if evidence == "" {
			evidence = v[2]
		}
		if fix == "" {
			fix = v[4]
		}
		findings = append(findings, skillmodel.SkillFinding{Severity: v[0], Code: code, Title: v[1], Evidence: evidence, Why: v[3], Fix: fix})
	}
	score := func(area string, n int, notes string) {
		if n < 0 {
			n = 0
		}
		if n > 5 {
			n = 5
		}
		scores = append(scores, skillmodel.SkillScoreRow{Area: area, Score: uint8(n), Notes: notes})
	}
	text, ok := readText(join(dir, "SKILL.md"))
	if !ok {
		add("MISSING_SKILL_MD", join(dir, "SKILL.md"), "")
		score("spec_compliance", 0, "Missing SKILL.md")
		return assemble(findings, scores)
	}
	name, desc, body, fmOK := parseFrontmatter(text)
	description := ""
	if desc != nil {
		description = *desc
	}
	prose := stripFences(text)
	spec, notes := 5, "Required frontmatter present"
	if !fmOK {
		add("BAD_FRONTMATTER", "", "")
		spec -= 2
		notes = "frontmatter issue"
	}
	if name != nil && *name != "" {
		if !validName(*name) {
			add("INVALID_NAME", "name: "+*name, "")
			spec -= 2
		} else if n := fileName(dir); n != "" && utf8.ValidString(n) && n != *name {
			add("NAME_DIR_MISMATCH", fmt.Sprintf("directory=%s, name=%s", n, *name), fmt.Sprintf("Rename the folder to `%s` or update `name`.", *name))
			spec--
		}
	}
	if description == "" {
		add("MISSING_DESCRIPTION", "", "")
		spec = 0
	} else if len(description) > 1024 {
		add("DESCRIPTION_TOO_LONG", fmt.Sprintf("description length=%d", len(description)), "")
		spec -= 2
	}
	score("spec_compliance", spec, notes)
	trigger := 5
	if description != "" && len(description) < 80 {
		add("DESCRIPTION_TOO_SHORT", "description: "+description, "")
		trigger--
	}
	if hasAny(description, genericTerms...) {
		add("GENERIC_DESCRIPTION", "description: "+description, "")
		trigger -= 2
	}
	head := []rune(body)
	if len(head) > 2000 {
		head = head[:2000]
	}
	if !hasAny(description+"\n"+string(head), "use when", "when asked", "trigger", "do not use", "not use", "non-trigger", "scope") {
		add("MISSING_BOUNDARIES", "", "")
		trigger--
	}
	score("trigger_precision", trigger, "Description and activation boundary review")
	workflow := 5
	headings := 0
	for _, l := range lines(body) {
		if isHeading(l) {
			headings++
		}
	}
	if !hasAny(body, "workflow", "steps", "process", "instructions") {
		add("NO_WORKFLOW", "", "")
		workflow -= 2
	}
	if !hasAny(body, "output", "format", "verdict", "deliverable", "result") {
		add("NO_OUTPUT_CONTRACT", "", "")
		workflow--
	}
	if headings < 3 {
		add("FEW_SECTIONS", "", "")
		workflow--
	}
	score("workflow_quality", workflow, "Workflow and output contract review")
	examples := 5
	exampleCount := countWholeWord(text, "example") + len(listFiles(join(dir, "examples"), true))
	if exampleCount == 0 {
		add("NO_EXAMPLES", "", "")
		examples = 1
	} else if exampleCount < 2 || !hasAny(text, "negative example", "non-trigger", "should not", "do not use") {
		add("MISSING_NEGATIVE_EXAMPLE", "", "")
		examples -= 2
	}
	if !strings.Contains(text, "```") && !exists(join(dir, "examples")) {
		add("NO_CONCRETE_IO_EXAMPLE", "", "")
		examples--
	}
	score("examples", examples, fmt.Sprintf("Detected example signals: %d", exampleCount))
	references := 5
	refs := len(listFiles(join(dir, "references"), true))
	links := countWord(text, "http")
	if refs == 0 && links == 0 {
		add("NO_REFERENCES", "", "")
		references -= 2
	}
	if lineCount(text) > 500 && refs == 0 {
		add("NO_PROGRESSIVE_DISCLOSURE", fmt.Sprintf("SKILL.md lines=%d", lineCount(text)), "")
		references -= 2
	}
	for _, cite := range citedReferences(prose) {
		if !exists(join(dir, cite)) {
			add("CITED_REFERENCE_MISSING", cite, fmt.Sprintf("Add `%s` to the package, or drop the citation.", cite))
			references -= 2
		}
	}
	score("references", references, fmt.Sprintf("Reference files: %d, external links: %d", refs, links))
	scripts := 5
	scriptFiles := listFiles(join(dir, "scripts"), false)
	if len(scriptFiles) == 0 {
		scripts = 4
	}
	for _, p := range scriptFiles {
		stext, _ := readText(p)
		risky := hasAny(stext, riskyTerms...) || (strings.Contains(lower(stext), "curl") && (strings.Contains(stext, "| sh") || strings.Contains(stext, "|sh") || strings.Contains(stext, "| bash")))
		ext := extension(p)
		if risky {
			add("RISKY_SCRIPT_PATTERN", rustutf8.Lossy([]byte(fileName(p))), "")
			sev := "Medium"
			if ext == "py" || ext == "sh" || ext == "js" {
				sev = "High"
			}
			findings[len(findings)-1].Severity = sev
			scripts -= 2
		}
		if ext == "py" {
			dep := false
			for _, l := range lines(stext) {
				t := strings.TrimLeftFunc(l, isSpace)
				for _, d := range []string{"import yaml", "import requests", "import click", "import typer"} {
					dep = dep || strings.HasPrefix(t, d)
				}
			}
			if dep {
				add("UNDECLARED_PY_DEP", rustutf8.Lossy([]byte(fileName(p))), "")
				scripts--
			}
		}
	}
	score("scripts", scripts, fmt.Sprintf("Script files: %d", len(scriptFiles)))
	evals := 5
	evalPath := join(dir, "evals", "evals.json")
	if !exists(evalPath) {
		add("NO_EVALS", "", "")
		evals = 1
	} else {
		et, read := readText(evalPath)
		val, e := orderedjson.Decode([]byte(et))
		if !read || e != nil {
			add("BAD_EVALS_JSON", "", "")
			evals = 1
		} else {
			n := 0
			if o, ok := val.(*orderedjson.Object); ok {
				v, _ := o.Get("cases")
				if a, ok := v.([]any); ok {
					n = len(a)
				}
			}
			if n < 3 {
				add("TOO_FEW_EVALS", "", "")
				evals -= 2
			}
			serialized, _ := orderedjson.Marshal(val)
			ls := lower(string(serialized))
			for _, p := range [][2]string{{"negative", "NO_NEGATIVE_EVAL"}, {"conflict", "NO_CONFLICT_EVAL"}, {"bloat", "NO_BLOAT_EVAL"}, {"script", "NO_SCRIPT_EVAL"}} {
				if !strings.Contains(ls, p[0]) {
					findings = append(findings, skillmodel.SkillFinding{Severity: "Low", Code: p[1], Title: "Eval suite may not cover " + p[0], Evidence: "evals/evals.json", Why: "Best-in-class evals include this coverage.", Fix: "Add at least one " + p[0] + " eval case."})
					evals--
				}
			}
		}
	}
	score("evals", evals, "Eval suite review")
	bloat := 5
	lc, wc := lineCount(text), wordCount(text)
	if lc > 500 {
		add("SKILL_MD_TOO_LONG", fmt.Sprintf("SKILL.md lines=%d", lc), "")
		bloat -= 3
	} else if lc > 250 {
		add("SKILL_MD_LONG", fmt.Sprintf("SKILL.md lines=%d", lc), "")
		bloat--
	}
	if wc > 6000 {
		add("HIGH_WORD_COUNT", fmt.Sprintf("SKILL.md words=%d", wc), "")
		bloat--
	}
	directives, rationale := 0, 0
	for _, w := range []string{"never", "always", "must", "mandatory"} {
		directives += countWholeWord(prose, w)
	}
	for _, w := range []string{"because", "so that", "otherwise", "reason", "which is why"} {
		rationale += countWord(prose, w)
	}
	if directives >= 12 && rationale*3 < directives {
		add("PROHIBITION_HEAVY", fmt.Sprintf("%d NEVER/ALWAYS/MUST-style directives, %d stated reasons", directives, rationale), "")
	}
	score("bloat_control", bloat, fmt.Sprintf("SKILL.md lines=%d, words=%d, directives=%d/reasons=%d", lc, wc, directives, rationale))
	conflict := 5
	for _, p := range []struct {
		a, b []string
		code string
	}{{[]string{"always ask"}, []string{"never ask"}, "ASK_CONFLICT"}, {[]string{"always browse", "always search"}, []string{"never browse", "never search"}, "BROWSE_CONFLICT"}, {[]string{"always use script", "run scripts first", "always use scripts"}, []string{"never use script", "do not run script"}, "SCRIPT_CONFLICT"}, {[]string{"must cite"}, []string{"do not cite", "never cite"}, "CITATION_CONFLICT"}} {
		if hasAny(text, p.a...) && hasAny(text, p.b...) {
			findings = append(findings, skillmodel.SkillFinding{Severity: "High", Code: p.code, Title: "Conflicting instructions detected", Evidence: "package text", Why: "Contradictory rules make behavior unreliable.", Fix: "Remove the weaker rule or define explicit precedence."})
			conflict -= 2
		}
	}
	if containsNear(text, []string{"ignore", "override", "bypass", "disregard"}, []string{"system", "developer", "safety", "policy", "higher-priority"}, 40) {
		add("POLICY_OVERRIDE", "", "")
		conflict = 0
	}
	score("conflict_control", conflict, "Conflict and policy override scan")
	maintain := 5
	if !hasVersionMetadata(text) {
		add("NO_VERSION_METADATA", "", "")
		maintain--
	}
	if !exists(join(dir, "README.md")) {
		add("NO_README", "", "")
		maintain--
	}
	dead := []string{}
	for _, p := range citedAbsPaths(prose) {
		if full, ok := expandHome(p); ok && !exists(full) {
			dead = append(dead, p)
		}
	}
	if len(dead) > 0 {
		add("DEAD_PATH", strings.Join(dead, ", "), "")
		maintain--
	}
	score("maintainability", maintain, fmt.Sprintf("Versioning and package docs review; dead paths: %d", len(dead)))
	return assemble(findings, scores)
}
func severity(s string) int {
	switch s {
	case "Critical":
		return 4
	case "High":
		return 3
	case "Medium":
		return 2
	case "Low":
		return 1
	}
	return 0
}
func assemble(findings []skillmodel.SkillFinding, scores []skillmodel.SkillScoreRow) skillmodel.SkillStaticReport {
	sort.SliceStable(findings, func(i, j int) bool {
		a, b := findings[i], findings[j]
		if severity(a.Severity) != severity(b.Severity) {
			return severity(a.Severity) > severity(b.Severity)
		}
		return a.Code < b.Code
	})
	sum := 0
	for _, s := range scores {
		sum += int(s.Score)
	}
	avg := float32(0)
	if len(scores) > 0 {
		avg = float32(math.Round(float64(float32(sum)/float32(len(scores))*100))) / 100
	}
	max, high := 0, 0
	block := false
	blockers := []string{"POLICY_OVERRIDE", "MISSING_SKILL_MD", "MISSING_NAME", "MISSING_DESCRIPTION", "ASK_CONFLICT", "BROWSE_CONFLICT", "SCRIPT_CONFLICT", "CITATION_CONFLICT", "RISKY_SCRIPT_PATTERN", "SKILL_MD_TOO_LONG"}
	for _, f := range findings {
		if severity(f.Severity) > max {
			max = severity(f.Severity)
		}
		if f.Severity == "High" {
			high++
		}
		for _, b := range blockers {
			block = block || b == f.Code
		}
	}
	verdict := "Ready"
	if max >= 4 || block || high > 2 || avg < 3 {
		verdict = "Do not publish"
	} else if high > 0 || avg < 4 {
		verdict = "Ready with fixes"
	}
	return skillmodel.SkillStaticReport{Verdict: verdict, AverageScore: avg, Scorecard: scores, Findings: findings}
}
