package issues

import "strings"

func BuildPageCQL(spaceKey *string, query string) string { return buildPageCQL(spaceKey, query, false) }
func BuildPageTextCQL(spaceKey *string, query string) string {
	return buildPageCQL(spaceKey, query, true)
}
func buildPageCQL(spaceKey *string, query string, fullText bool) string {
	q := strings.TrimSpace(query)
	digits := q != ""
	for i := 0; i < len(q); i++ {
		digits = digits && q[i] >= '0' && q[i] <= '9'
	}
	if digits {
		return "type=page and id=" + q
	}
	escaped := strings.ReplaceAll(strings.ReplaceAll(q, `\`, `\\`), `"`, `\"`)
	space := ""
	if spaceKey != nil && strings.TrimSpace(*spaceKey) != "" {
		space = ` and space="` + strings.TrimSpace(*spaceKey) + `"`
	}
	if fullText {
		return `type=page` + space + ` and (title ~ "` + escaped + `" or text ~ "` + escaped + `")`
	}
	return `type=page` + space + ` and title ~ "` + escaped + `"`
}
