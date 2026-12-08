package livetail

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const LiveCap = 16 * 1024

type ScreenParts struct{ Draft, Input, Status string }

func isRule(r string) bool {
	t := strings.TrimSpace(r)
	if len(t) < 8 {
		return false
	}
	for _, c := range t {
		if !strings.ContainsRune("─━╌-═", c) {
			return false
		}
	}
	return true
}
func isInput(r string) bool {
	t := strings.TrimLeftFunc(r, unicode.IsSpace)
	return strings.HasPrefix(t, "❯") || strings.HasPrefix(t, "│ >") || strings.HasPrefix(t, "│ ❯")
}
func stripPrompt(r string) string {
	t := strings.TrimLeftFunc(r, unicode.IsSpace)
	t = strings.TrimLeft(t, "│")
	t = strings.TrimLeftFunc(t, unicode.IsSpace)
	t = strings.TrimLeft(t, "❯>")
	t = strings.TrimRight(t, "│")
	return strings.TrimSpace(t)
}
func SplitScreen(rows []string) ScreenParts {
	p := ScreenParts{Draft: LiveDraft(rows)}
	i := -1
	for n, r := range rows {
		if isInput(r) {
			i = n
		}
	}
	if i < 0 {
		return p
	}
	input := []string{stripPrompt(rows[i])}
	j := i + 1
	for ; j < len(rows); j++ {
		r := rows[j]
		if isRule(r) || strings.TrimSpace(r) == "" || strings.HasPrefix(strings.TrimLeftFunc(r, unicode.IsSpace), "╰") {
			break
		}
		input = append(input, stripPrompt(r))
	}
	p.Input = strings.TrimSpace(strings.Join(input, "\n"))
	status := []string{}
	for _, r := range rows[j:] {
		r = strings.TrimSpace(r)
		if r != "" && !isRule(r) && !strings.HasPrefix(r, "╰") {
			status = append(status, strings.Join(strings.Fields(r), " "))
		}
	}
	p.Status = strings.Join(status, " · ")
	return p
}
func hasTimer(t string) bool {
	for i := 0; i < len(t); i++ {
		if t[i] != '(' {
			continue
		}
		j := i + 1
		for j < len(t) && t[j] >= '0' && t[j] <= '9' {
			j++
		}
		if j > i+1 && j < len(t) && strings.ContainsRune("hms", rune(t[j])) {
			return true
		}
	}
	return false
}
func isSpinner(r string) bool {
	t := strings.TrimLeftFunc(r, unicode.IsSpace)
	first, _ := utf8.DecodeRuneInString(t)
	return strings.Contains(t, "esc to interrupt") || strings.Contains(t, "(esc to") || strings.Contains(t, "ctrl+b to run in background") || strings.HasPrefix(t, "Tip:") || strings.HasPrefix(t, "※ Tip:") || strings.Contains(t, "…") && hasTimer(t) || strings.ContainsRune("✻✶✳✢✽⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏", first) && strings.Contains(t, "…")
}
func LiveDraft(rows []string) string {
	end := len(rows)
	for i, r := range rows {
		t := strings.TrimLeftFunc(r, unicode.IsSpace)
		if isInput(r) || strings.HasPrefix(t, "╭─") || strings.HasPrefix(t, "╰─") {
			end = i
		}
	}
	for end > 0 && (isRule(rows[end-1]) || strings.TrimSpace(rows[end-1]) == "") {
		end--
	}
	start := 0
	for i, r := range rows[:end] {
		t := strings.TrimLeftFunc(r, unicode.IsSpace)
		if (strings.HasPrefix(t, "> ") || strings.HasPrefix(t, "› ")) && !strings.HasPrefix(t, "> >") {
			start = i + 1
		}
	}
	out := []string{}
	blank := 0
	for _, r := range rows[start:end] {
		if isSpinner(r) || isRule(r) {
			continue
		}
		if strings.TrimSpace(r) == "" {
			blank++
			if blank > 1 || len(out) == 0 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, r)
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	text := strings.Join(out, "\n")
	if len(text) > LiveCap {
		at := len(text) - LiveCap
		for at < len(text) && !utf8.RuneStart(text[at]) {
			at++
		}
		text = "…" + text[at:]
	}
	return text
}

// GitBranch reads HEAD without starting git, including a worktree gitdir file.
func GitBranch(cwd string) *string {
	var gd string
	for dir := cwd; ; {
		g := filepath.Join(dir, ".git")
		m, e := os.Stat(g)
		if e == nil && m.IsDir() {
			gd = g
			break
		}
		if e == nil && m.Mode().IsRegular() {
			raw, e := os.ReadFile(g)
			if e != nil || !utf8.Valid(raw) {
				return nil
			}
			target, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
			if !ok {
				return nil
			}
			target = strings.TrimSpace(target)
			gd = target
			if !filepath.IsAbs(target) {
				gd = filepath.Join(dir, target)
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir || dir == "." {
			return nil
		}
		dir = parent
	}
	raw, e := os.ReadFile(filepath.Join(gd, "HEAD"))
	if e != nil || !utf8.Valid(raw) {
		return nil
	}
	head := strings.TrimSpace(string(raw))
	if branch, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok {
		return &branch
	}
	r := []rune(head)
	if len(r) > 8 {
		r = r[:8]
	}
	head = string(r)
	return &head
}
