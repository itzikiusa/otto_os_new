package product

import (
	"otto/internal/orderedjson"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"strings"
	"unicode"
)

type ParsedTask struct{ Title, Description string }

func headingTitle(line string) *string {
	hashes := 0
	for hashes < len(line) && line[hashes] == '#' {
		hashes++
	}
	if hashes < 2 || hashes > 4 || hashes == len(line) || line[hashes] != ' ' {
		return nil
	}
	rest := strings.TrimSpace(line[hashes:])
	if rest == "" {
		return nil
	}
	return &rest
}
func stripTaskPrefix(title string) string {
	if len(title) < 5 {
		return title
	}
	prefix := []byte(title[:5])
	for i, c := range prefix {
		if c >= 'A' && c <= 'Z' {
			prefix[i] = c + 32
		}
	}
	if string(prefix) != "task " {
		return title
	}
	i := 5
	for i < len(title) && title[i] >= '0' && title[i] <= '9' {
		i++
	}
	if i == 5 {
		return title
	}
	after := strings.TrimLeftFunc(title[i:], unicode.IsSpace)
	after = strings.TrimLeft(after, ":-.)")
	after = strings.TrimLeftFunc(after, unicode.IsSpace)
	if after != "" {
		return after
	}
	return title
}
func ParsePlanTasks(markdown string) []ParsedTask {
	tasks := []ParsedTask{}
	var body strings.Builder
	lines := strings.Split(markdown, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if heading := headingTitle(line); heading != nil {
			if len(tasks) > 0 {
				tasks[len(tasks)-1].Description = strings.TrimSpace(body.String())
			}
			body.Reset()
			tasks = append(tasks, ParsedTask{Title: stripTaskPrefix(*heading)})
		} else if len(tasks) > 0 {
			body.WriteString(line)
			body.WriteByte('\n')
		}
	}
	if len(tasks) > 0 {
		tasks[len(tasks)-1].Description = strings.TrimSpace(body.String())
	}
	out := tasks[:0]
	for _, task := range tasks {
		if task.Title != "" {
			out = append(out, task)
		}
	}
	return out
}
func ParsePlannerTasks(reply string) []ParsedTask {
	out := []ParsedTask{}
	raw := swarm.ExtractPlan(reply)
	if raw == nil {
		return out
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return out
	}
	o, ok := v.(*orderedjson.Object)
	if !ok {
		return out
	}
	value, _ := o.Get("tasks")
	tasks, ok := value.([]any)
	if !ok {
		return out
	}
	for _, value := range tasks {
		task, ok := value.(*orderedjson.Object)
		if !ok {
			continue
		}
		v, _ := task.Get("title")
		title, ok := v.(string)
		if !ok {
			continue
		}
		title = strings.TrimSpace(title)
		if title == "" {
			continue
		}
		v, _ = task.Get("description")
		description, _ := v.(string)
		out = append(out, ParsedTask{Title: title, Description: description})
	}
	return out
}
func ParseDiscoveryTasks(reply string) []ParsedTask { return ParsePlannerTasks(reply) }
func DerivedDiscoveryStatus(tasks []swarmrepo.SwarmTask, persisted string) string {
	done := len(tasks) > 0
	for _, t := range tasks {
		if t.Status == "error" {
			return "error"
		}
		if t.Status != "done" {
			done = false
		}
	}
	if done {
		return "done"
	}
	return persisted
}
