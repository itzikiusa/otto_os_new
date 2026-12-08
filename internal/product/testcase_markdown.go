package product

import (
	"encoding/json"
	"otto/internal/productrepo"
	"otto/internal/serdejson"
	"sort"
	"strconv"
	"strings"
)

var stepsSchema = serdejson.Schema{Name: "StepsJson", Fields: []serdejson.Field{{Name: "preconditions", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "steps", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "expected", Kind: serdejson.String, Default: true}}}

func RenderTestcasesMarkdown(title string, cases []productrepo.ProductTestcase) string {
	categories := []string{}
	seen := map[string]bool{}
	for _, category := range []string{"happy", "validation", "error", "edge"} {
		for _, c := range cases {
			if c.Category == category && !seen[category] {
				seen[category] = true
				categories = append(categories, category)
			}
		}
	}
	canonical := len(categories)
	for _, c := range cases {
		if !seen[c.Category] {
			seen[c.Category] = true
			categories = append(categories, c.Category)
		}
	}
	sort.Strings(categories[canonical:])
	var out strings.Builder
	out.WriteString("# Test Cases — " + title + "\n")
	for _, category := range categories {
		group := []productrepo.ProductTestcase{}
		for _, c := range cases {
			if c.Category == category {
				group = append(group, c)
			}
		}
		sort.SliceStable(group, func(i, j int) bool {
			if group[i].OrderIdx != group[j].OrderIdx {
				return group[i].OrderIdx < group[j].OrderIdx
			}
			return group[i].Title < group[j].Title
		})
		label := category
		if len(label) > 0 && label[0] >= 'a' && label[0] <= 'z' {
			label = string(label[0]-32) + label[1:]
		}
		out.WriteString("\n## " + label + "\n")
		for _, c := range group {
			out.WriteString("\n### " + c.Title + "\n")
			out.WriteString("\n**Priority:** " + c.Priority + "\n")
			fields, failure := serdejson.Parse([]byte(c.StepsJSON), stepsSchema)
			if failure != nil {
				continue
			}
			var preconditions, steps []string
			var expected string
			if raw, ok := fields["preconditions"]; ok {
				_ = json.Unmarshal(raw, &preconditions)
			}
			if raw, ok := fields["steps"]; ok {
				_ = json.Unmarshal(raw, &steps)
			}
			if raw, ok := fields["expected"]; ok {
				_ = json.Unmarshal(raw, &expected)
			}
			if len(preconditions) > 0 {
				out.WriteString("\n**Preconditions:**\n")
				for _, p := range preconditions {
					out.WriteString("- " + p + "\n")
				}
			}
			if len(steps) > 0 {
				out.WriteString("\n**Steps:**\n")
				for i, s := range steps {
					out.WriteString(strconv.Itoa(i+1) + ". " + s + "\n")
				}
			}
			if expected != "" {
				out.WriteString("\n**Expected:** " + expected + "\n")
			}
		}
	}
	return out.String()
}
