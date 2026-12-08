// Package connectionimport parses provided vendor connection configuration.
// Pure parsers never discover a home directory, read a file, or resolve secrets.
package connectionimport

import (
	"encoding/xml"
	"errors"
	"io"
	"otto/internal/connectionsrepo"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
)

type ImportSource string

const (
	MysqlWorkbench ImportSource = "mysql_workbench"
	Dbeaver        ImportSource = "dbeaver"
	Datagrip       ImportSource = "datagrip"
	Nosqlbooster   ImportSource = "nosqlbooster"
)

type ParsedConnection struct {
	Source        ImportSource                    `json:"source"`
	Name          string                          `json:"name"`
	Kind          *connectionsrepo.ConnectionKind `json:"kind"`
	Params        *orderedjson.Object             `json:"params"`
	Supported     bool                            `json:"supported"`
	NeedsPassword bool                            `json:"needs_password"`
	Note          *string                         `json:"note"`
}

type xmlNode struct {
	name            xml.Name
	attrs           []xml.Attr
	children        []*xmlNode
	firstContent    bool
	firstTextActive bool
	text            *string
	namespaces      map[string]bool
}

func (n *xmlNode) attr(key string) (string, bool) {
	for _, a := range n.attrs {
		// roxmltree attribute("key") matches by local name, regardless of a
		// namespace; namespace declarations themselves are not attributes.
		if a.Name.Space == "xmlns" || a.Name.Space == "" && a.Name.Local == "xmlns" {
			continue
		}
		if a.Name.Local == key {
			return a.Value, true
		}
	}
	return "", false
}

func parseXML(raw string) (*xmlNode, error) {
	// roxmltree tokenizer.rs skips one leading UTF-8 BOM before XML tokens.
	raw = strings.TrimPrefix(raw, "\ufeff")
	d := xml.NewDecoder(strings.NewReader(raw))
	doc := &xmlNode{namespaces: map[string]bool{"http://www.w3.org/XML/1998/namespace": true}}
	stack := []*xmlNode{doc}
	for {
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		parent := stack[len(stack)-1]
		switch v := token.(type) {
		case xml.StartElement:
			if len(stack) == 1 && len(doc.children) != 0 {
				return nil, errors.New("multiple root elements")
			}
			n := &xmlNode{name: v.Name, attrs: append([]xml.Attr(nil), v.Attr...), namespaces: map[string]bool{}}
			for uri := range parent.namespaces {
				n.namespaces[uri] = true
			}
			for _, a := range v.Attr {
				if a.Name.Space == "xmlns" || a.Name.Space == "" && a.Name.Local == "xmlns" {
					n.namespaces[a.Value] = true
				}
			}
			if n.name.Space != "" && !n.namespaces[n.name.Space] {
				return nil, errors.New("unbound XML namespace")
			}
			seen := map[xml.Name]bool{}
			for _, a := range v.Attr {
				if seen[a.Name] {
					return nil, errors.New("duplicate XML attribute")
				}
				seen[a.Name] = true
				if a.Name.Space != "" && a.Name.Space != "xmlns" && !n.namespaces[a.Name.Space] {
					return nil, errors.New("unbound XML attribute namespace")
				}
			}
			parent.firstContent = true
			parent.firstTextActive = false
			parent.children = append(parent.children, n)
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) == 1 {
				return nil, errors.New("unexpected XML end")
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			text := string(v)
			if len(stack) == 1 && strings.TrimSpace(text) != "" {
				return nil, errors.New("text outside XML root")
			}
			if !parent.firstContent {
				parent.text = &text
				parent.firstContent = true
				parent.firstTextActive = true
			} else if parent.firstTextActive {
				*parent.text += text
			}
		case xml.Directive:
			// roxmltree's default parser disallows DTD declarations. Never resolve
			// external entities or interpret directives as local file references.
			return nil, errors.New("DTD/directive declarations are not allowed")
		case xml.Comment, xml.ProcInst:
			parent.firstContent = true
			parent.firstTextActive = false
		}
	}
	if len(stack) != 1 || len(doc.children) != 1 {
		return nil, errors.New("missing or unclosed XML root")
	}
	return doc, nil
}

func childValue(n *xmlNode, key string) *string {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if k, ok := c.attr("key"); ok && k == key {
			return c.text
		}
	}
	return nil
}
func dictValue(n *xmlNode, key string) *string {
	v := childValue(n, key)
	if v != nil && *v != "" {
		return v
	}
	return nil
}
func textOrEmpty(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
func u16(raw string) *uint16 {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if s == "" {
		return nil
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return nil
		}
	}
	v, err := strconv.ParseUint(s, 10, 16)
	if err != nil {
		return nil
	}
	out := uint16(v)
	return &out
}
func tlsBlock(mode string, verify bool, ca *string) *orderedjson.Object {
	o := orderedjson.New()
	o.Set("mode", mode)
	o.Set("verify", verify)
	if ca != nil && *ca != "" {
		o.Set("ca_cert", *ca)
	}
	return o
}

func ParseMySQLWorkbench(content string) ([]ParsedConnection, []string) {
	out, warnings := []ParsedConnection{}, []string{}
	doc, err := parseXML(content)
	if err != nil {
		return out, append(warnings, "could not parse connections.xml: "+err.Error())
	}
	// Preorder, preserving vendor document order. No recursive call/depth cap.
	stack := []*xmlNode{doc}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for i := len(n.children) - 1; i >= 0; i-- {
			stack = append(stack, n.children[i])
		}
		if kind, _ := n.attr("struct-name"); kind != "db.mgmt.Connection" {
			continue
		}
		name := textOrEmpty(childValue(n, "name"))
		if strings.TrimSpace(name) == "" {
			name = "Unnamed"
		}
		var pv *xmlNode
		for _, c := range n.children {
			if key, _ := c.attr("key"); key == "parameterValues" {
				pv = c
				break
			}
		}
		host, user, schema := textOrEmpty(dictValue(pv, "hostName")), textOrEmpty(dictValue(pv, "userName")), textOrEmpty(dictValue(pv, "schema"))
		if strings.TrimSpace(host) == "" {
			warnings = append(warnings, "'"+name+"' has no host — skipped")
			continue
		}
		params := orderedjson.New()
		params.Set("host", host)
		if port := u16(textOrEmpty(dictValue(pv, "port"))); port != nil {
			params.Set("port", uint64(*port))
		}
		if strings.TrimSpace(user) != "" {
			params.Set("user", user)
		}
		if strings.TrimSpace(schema) != "" {
			params.Set("db", schema)
		}
		level, err := strconv.ParseInt(strings.TrimSpace(textOrEmpty(dictValue(pv, "useSSL"))), 10, 64)
		if err != nil {
			level = 0
		}
		if level >= 1 {
			mode, verify := "required", level >= 3
			if level == 1 {
				mode = "preferred"
			}
			params.Set("tls", tlsBlock(mode, verify, dictValue(pv, "sslCA")))
		}
		kind := connectionsrepo.Mysql
		out = append(out, ParsedConnection{Source: MysqlWorkbench, Name: name, Kind: &kind, Params: params, Supported: true, NeedsPassword: strings.TrimSpace(user) != ""})
	}
	return out, warnings
}
