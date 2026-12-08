package aws

import (
	"context"
	"encoding/xml"
	"strings"

	"otto/internal/aws/normalize"
)

const (
	maxEC2ProjectionPage  = 2 << 20
	maxEC2ProjectionBytes = 8 << 20
)

// EC2PageSource grants the projected read one sequential page at a time.
// The caller never sends a URL, action, region, state filter or continuation.
type EC2PageSource func() (body string, more bool, ok bool)

type EC2ListProjector func(context.Context, EC2PageSource) ([]normalize.EC2Instance, bool)

func (c *NativeClient) projectEC2List(ctx context.Context, target NativeTarget, state *string, project EC2ListProjector) ([]normalize.EC2Instance, error) {
	var acquired []ec2RawPage
	token := ""
	total := 0
	blocked, complete := false, false
	fetch := func() (string, bool, bool) {
		if blocked || complete || ctx.Err() != nil {
			return "", false, false
		}
		page := c.queryEC2Page(ctx, target, state, nil, token)
		acquired = append(acquired, page)
		total += len(page.body)
		if page.err != nil || page.status < 200 || page.status >= 300 ||
			len(page.body) > maxEC2ProjectionPage || total > maxEC2ProjectionBytes {
			blocked = true
			return "", false, false
		}
		var valid bool
		token, valid = ec2Continuation(page.body)
		if !valid {
			blocked = true
			return "", false, false
		}
		complete = token == "" || len(acquired) == ec2MaxPages
		return page.body, !complete, true
	}
	if rows, ok := project(ctx, fetch); ok && complete && !blocked && ctx.Err() == nil && rows != nil {
		return rows, nil
	}
	// The stock decoder sees the exact replies already obtained and only
	// reaches the provider for pages the selected worker did not request.
	raw, err := c.decodeEC2Pages(func(next string) ec2RawPage {
		if len(acquired) == 0 {
			return c.queryEC2Page(ctx, target, state, nil, next)
		}
		page := acquired[0]
		acquired[0] = ec2RawPage{}
		acquired = acquired[1:]
		return page
	})
	if err != nil {
		return nil, err
	}
	return normalize.NormalizeEC2Instances(raw), nil
}

// Read only the first direct nextToken child. The stock decoder looks for the
// same child and takes its immediate character data, including spaces.
func ec2Continuation(body string) (string, bool) {
	decoder := xml.NewDecoder(strings.NewReader(body))
	var token strings.Builder
	depth := 0
	seen, capture := false, false
	for {
		item, err := decoder.Token()
		if err != nil {
			return "", false
		}
		switch v := item.(type) {
		case xml.StartElement:
			depth++
			if !seen && depth == 2 && v.Name.Local == "nextToken" {
				seen, capture = true, true
			}
		case xml.CharData:
			if capture && depth == 2 {
				token.Write(v)
			}
		case xml.EndElement:
			if depth == 2 {
				capture = false
			}
			depth--
			if depth == 0 {
				return token.String(), true
			}
		}
	}
}
