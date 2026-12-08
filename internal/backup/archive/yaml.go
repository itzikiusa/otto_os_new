package archive

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

// yamlValue materializes configuration only. It never loads/includes a file or
// executes a tag. Free-form history documents do not take this path.
func yamlValue(raw string) (any, error) {
	var node yaml.Node
	d := yaml.NewDecoder(strings.NewReader(raw))
	if e := d.Decode(&node); e != nil {
		return nil, e
	}
	var extra yaml.Node
	if e := d.Decode(&extra); e != io.EOF {
		return nil, errors.New("multiple YAML documents")
	}
	return readYAML(&node, map[*yaml.Node]bool{}, 0)
}
func readYAML(n *yaml.Node, active map[*yaml.Node]bool, depth int) (any, error) {
	if n == nil || active[n] || depth > 128 {
		return nil, errors.New("recursive YAML")
	}
	active[n] = true
	defer delete(active, n)
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil, nil
		}
		return readYAML(n.Content[0], active, depth+1)
	case yaml.AliasNode:
		return readYAML(n.Alias, active, depth+1)
	case yaml.MappingNode:
		o := orderedjson.New()
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode {
				return nil, errors.New("non-scalar YAML key")
			}
			v, e := readYAML(n.Content[i+1], active, depth+1)
			if e != nil {
				return nil, e
			}
			o.Set(k.Value, v)
		}
		return o, nil
	case yaml.SequenceNode:
		out := []any{}
		for _, c := range n.Content {
			v, e := readYAML(c, active, depth+1)
			if e != nil {
				return nil, e
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.ScalarNode:
		switch n.Tag {
		case "!!null":
			return nil, nil
		case "!!bool":
			return strings.EqualFold(n.Value, "true"), nil
		case "!!int":
			var v any
			if e := n.Decode(&v); e != nil {
				return nil, e
			}
			switch x := v.(type) {
			case int:
				return int64(x), nil
			case int64:
				return x, nil
			case uint64:
				return x, nil
			default:
				return nil, errors.New("YAML integer range")
			}
		case "!!float":
			var v float64
			if e := n.Decode(&v); e != nil {
				return nil, e
			}
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, nil
			}
			return v, nil
		case "!!str", "!!timestamp", "":
			return n.Value, nil
		default:
			return nil, errors.New("unsupported YAML tag")
		}
	}
	return nil, errors.New("invalid YAML")
}
func yamlBytes(v any) (string, error) {
	n, e := writeYAML(v)
	if e != nil {
		return "", e
	}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	enc.CompactSeqIndent()
	if e = enc.Encode(n); e != nil {
		return "", e
	}
	if e = enc.Close(); e != nil {
		return "", e
	}
	return b.String(), nil
}
func writeYAML(v any) (*yaml.Node, error) {
	switch x := v.(type) {
	case *orderedjson.Object:
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		var err error
		x.Range(func(k string, v any) bool {
			child, e := writeYAML(v)
			if e != nil {
				err = e
				return false
			}
			n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, child)
			return true
		})
		return n, err
	case []any:
		n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, v := range x {
			child, e := writeYAML(v)
			if e != nil {
				return nil, e
			}
			n.Content = append(n.Content, child)
		}
		return n, nil
	case nil:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}, nil
	case string:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: x}, nil
	case bool:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(x)}, nil
	case float64:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: string(serdejson.MarshalFloat64(x))}, nil
	case int64, uint64:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprint(x)}, nil
	default:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprint(x)}, nil
	}
}
