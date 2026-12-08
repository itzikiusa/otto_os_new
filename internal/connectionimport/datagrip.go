package connectionimport

import "strings"

type DataGripLocal struct {
	Users map[string]string
	SSL   map[string]bool
}

func descendants(n *xmlNode) []*xmlNode {
	out := []*xmlNode{}
	stack := []*xmlNode{n}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		out = append(out, node)
		for i := len(node.children) - 1; i >= 0; i-- {
			stack = append(stack, node.children[i])
		}
	}
	return out
}
func findTag(n *xmlNode, tag string) *xmlNode {
	for _, c := range descendants(n) {
		if c.name.Local == tag {
			return c
		}
	}
	return nil
}
func tagText(n *xmlNode, tag string) *string {
	if c := findTag(n, tag); c != nil {
		return c.text
	}
	return nil
}
func ParseDataGripLocal(content string) DataGripLocal {
	l := DataGripLocal{Users: map[string]string{}, SSL: map[string]bool{}}
	doc, e := parseXML(content)
	if e != nil {
		return l
	}
	for _, ds := range descendants(doc) {
		if ds.name.Local != "data-source" {
			continue
		}
		uuid, ok := ds.attr("uuid")
		if !ok {
			continue
		}
		if user := tagText(ds, "user-name"); user != nil && *user != "" {
			l.Users[uuid] = *user
		}
		if ssl := findTag(ds, "ssl-config"); ssl != nil {
			enabled := true
			if attr, _ := ssl.attr("enabled"); attr == "false" {
				enabled = false
			}
			if mode := tagText(ssl, "mode"); mode != nil && asciiLower(*mode) == "disabled" {
				enabled = false
			}
			l.SSL[uuid] = enabled
		}
	}
	return l
}
func ParseDataGrip(content string, local DataGripLocal) ([]ParsedConnection, []string) {
	out, warnings := []ParsedConnection{}, []string{}
	doc, e := parseXML(content)
	if e != nil {
		return out, append(warnings, "could not parse dataSources.xml: "+e.Error())
	}
	for _, ds := range descendants(doc) {
		if ds.name.Local != "data-source" {
			continue
		}
		name, _ := ds.attr("name")
		if strings.TrimSpace(name) == "" {
			name = "Unnamed"
		}
		uuid, _ := ds.attr("uuid")
		driver, url := strings.TrimSpace(textOrEmpty(tagText(ds, "driver-ref"))), strings.TrimSpace(textOrEmpty(tagText(ds, "jdbc-url")))
		token := driver
		if token == "" {
			if j := ParseJDBCURL(url); j != nil {
				token = j.Scheme
			}
		}
		kind, e := KindForEngine(token)
		if e != nil {
			out = append(out, unsupported(Datagrip, name, e.Error()))
			continue
		}
		parts := ParseJDBCURL(url)
		if parts == nil {
			warnings = append(warnings, "'"+name+"' has no parseable JDBC URL — skipped")
			continue
		}
		var user *string
		if u, ok := local.Users[uuid]; ok {
			user = &u
		}
		params := buildDBParams(kind, parts.Host, parts.Port, user, parts.DB, nil, local.SSL[uuid])
		out = append(out, ParsedConnection{Source: Datagrip, Name: name, Kind: &kind, Params: params, Supported: true, NeedsPassword: user != nil})
	}
	return out, warnings
}
