// Package outline implements the Markdown document outline used by the Otto IDE.
package outline

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type symbol struct {
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Line     uint32   `json:"line"`
	EndLine  uint32   `json:"end_line"`
	Children []symbol `json:"children"`
}

// Handle computes the outline for an authorized buffer that the host has
// classified as Markdown. The path is document metadata and is never opened.
func Handle(input json.RawMessage) (any, error) {
	var request struct {
		Path   *string `json:"path"`
		Source *string `json:"source"`
	}
	if err := json.Unmarshal(input, &request); err != nil {
		return nil, fmt.Errorf("decode Markdown outline request: %w", err)
	}
	if request.Path == nil || request.Source == nil {
		return nil, errors.New("Markdown outline requires path and source strings")
	}

	return markdownSymbols(*request.Source), nil
}

// Match Otto's line-based heading rules, including headings inside fenced
// regions and hashes immediately followed by text.
func markdownSymbols(source string) []symbol {
	headingKinds := [...]string{"h1", "h2", "h3", "h4", "h5", "h6"}
	symbols := []symbol{}
	emptyChildren := []symbol{}
	for lineNumber := uint32(1); source != ""; lineNumber++ {
		line, rest, _ := strings.Cut(source, "\n")
		source = rest
		line = strings.TrimSpace(line)

		level := 0
		for level < len(line) && line[level] == '#' {
			level++
		}
		if level < 1 || level > len(headingKinds) {
			continue
		}
		title := strings.TrimSpace(line[level:])
		if title == "" {
			continue
		}
		symbols = append(symbols, symbol{
			Name:     title,
			Kind:     headingKinds[level-1],
			Line:     lineNumber,
			EndLine:  lineNumber,
			Children: emptyChildren,
		})
	}
	return symbols
}
