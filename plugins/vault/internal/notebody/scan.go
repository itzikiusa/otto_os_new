// Package notebody projects indexing metadata from a UTF-8 Markdown body.
package notebody

import (
	"encoding/binary"
	"math/bits"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Heading struct {
	Level uint8  `json:"level"`
	Text  string `json:"text"`
	Line  uint32 `json:"line"`
}

type Link struct {
	RawTarget string  `json:"raw_target"`
	DstPath   *string `json:"dst_path"`
	Kind      string  `json:"kind"`
	Anchor    *string `json:"anchor"`
	Alias     *string `json:"alias"`
}

type Metadata struct {
	Headings  []Heading `json:"headings"`
	Links     []Link    `json:"links"`
	Tags      []string  `json:"tags"`
	WordCount int       `json:"word_count"`
}

type fence struct {
	character byte
	width     int
}

// Scan takes the body after the host's frontmatter split.
func Scan(body string) Metadata {
	result := Metadata{WordCount: countWords(body), Headings: []Heading{}, Links: []Link{}, Tags: []string{}}
	seenTags := make(map[string]struct{})
	var open fence
	var lineNumber uint32
	for body != "" {
		line, rest, terminated := strings.Cut(body, "\n")
		if terminated {
			line = strings.TrimSuffix(line, "\r")
		}
		trimmed := strings.TrimLeftFunc(line, unicode.IsSpace)
		if open.width > 0 {
			if width := countRun(trimmed, open.character); width >= open.width && strings.TrimSpace(trimmed[width:]) == "" {
				open = fence{}
			}
		} else if next := openingFence(trimmed); next.width > 0 {
			open = next
		} else {
			if count := countRun(trimmed, '#'); count >= 1 && count <= 6 && len(trimmed) > count &&
				(trimmed[count] == ' ' || trimmed[count] == '\t') {
				result.Headings = append(result.Headings, Heading{uint8(count), strings.TrimSpace(trimmed[count+1:]), lineNumber})
			}
			scanLine(line, &result, seenTags)
		}
		lineNumber++
		body = rest
	}
	return result
}

func openingFence(line string) fence {
	if line == "" || (line[0] != '`' && line[0] != '~') {
		return fence{}
	}
	if length := countRun(line, line[0]); length >= 3 {
		return fence{line[0], length}
	}
	return fence{}
}

func countRun(text string, character byte) int {
	i := 0
	for i < len(text) && text[i] == character {
		i++
	}
	return i
}

func countWords(body string) int {
	const highBits = 0x8080808080808080
	const lowBits = 0x7f7f7f7f7f7f7f7f
	words := 0
	previousSpace := uint64(1)
	for len(body) != 0 {
		if len(body) >= 8 {
			word := binary.LittleEndian.Uint64([]byte(body[:8]))
			if word&highBits == 0 {
				// In each ASCII lane, the high bit of word+119 marks bytes
				// at least 9, while word+114 marks bytes at least 14.
				tabsAndNewlines := (word + 0x7777777777777777) &^ (word + 0x7272727272727272)
				// XOR makes a literal space a zero byte. Adding 127
				// sets the high bit in the remaining, nonzero lanes.
				spaces := ^((word ^ 0x2020202020202020) + lowBits)
				whitespace := (tabsAndNewlines | spaces) & highBits
				words += bits.OnesCount64(((whitespace << 8) | (previousSpace << 7)) &^ whitespace)
				previousSpace = whitespace >> 63
				body = body[8:]
				continue
			}
		}
		character, size := utf8.DecodeRuneInString(body)
		if unicode.IsSpace(character) {
			previousSpace = 1
		} else {
			words += int(previousSpace)
			previousSpace = 0
		}
		body = body[size:]
	}
	return words
}

func scanLine(line string, out *Metadata, seen map[string]struct{}) {
	for i := 0; i < len(line); {
		match := strings.IndexAny(line[i:], "`%[#")
		if match < 0 {
			return
		}
		i += match
		suffix := line[i:]
		switch line[i] {
		case '`':
			i += afterCodeSpan(suffix)
			continue
		case '%':
			if strings.HasPrefix(suffix, "%%") {
				end := strings.Index(suffix[2:], "%%")
				if end < 0 {
					return
				}
				i += end + 4
				continue
			}
		case '[':
			if strings.HasPrefix(suffix, "[[") {
				if end := strings.Index(suffix[2:], "]]"); end >= 0 {
					if link := wikiLink(suffix[2:2+end], i > 0 && line[i-1] == '!'); link != nil {
						out.Links = append(out.Links, *link)
					}
					i += end + 4
					continue
				}
			}
			if link, consumed := markdownLink(suffix); consumed > 0 {
				if link != nil {
					out.Links = append(out.Links, *link)
				}
				i += consumed
				continue
			}
		case '#':
			if i == 0 || strings.IndexByte(" \t(,[", line[i-1]) >= 0 {
				if tag := inlineTag(suffix[1:]); tag != "" {
					if _, exists := seen[tag]; !exists {
						seen[tag] = struct{}{}
						out.Tags = append(out.Tags, tag)
					}
					i += 1 + len(tag)
					continue
				}
			}
		}
		i++
	}
}

func afterCodeSpan(suffix string) int {
	width := countRun(suffix, '`')
	for index := width; index < len(suffix); {
		match := strings.IndexByte(suffix[index:], '`')
		if match < 0 {
			break
		}
		index += match
		closing := countRun(suffix[index:], '`')
		index += closing
		if closing == width {
			return index
		}
	}
	return width
}

func inlineTag(source string) string {
	length := 0
	alpha := false
	for _, character := range source {
		letter := unicode.IsLetter(character) || unicode.Is(unicode.Nl, character) || unicode.Is(unicode.Other_Alphabetic, character)
		if !letter && !unicode.IsNumber(character) && character != '_' && character != '-' && character != '/' {
			break
		}
		alpha = alpha || letter
		length += utf8.RuneLen(character)
	}
	if alpha {
		return source[:length]
	}
	return ""
}

func optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func wikiLink(inner string, embed bool) *Link {
	target, alias, _ := strings.Cut(inner, "|")
	path, anchor, _ := strings.Cut(target, "#")
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	kind := "wiki"
	if embed {
		kind = "embed"
	}
	return &Link{RawTarget: path, Kind: kind, Anchor: optional(strings.TrimSpace(anchor)), Alias: optional(strings.TrimSpace(alias))}
}

func markdownLink(suffix string) (*Link, int) {
	close := strings.IndexByte(suffix, ']')
	if close < 0 || close+1 >= len(suffix) || suffix[close+1] != '(' {
		return nil, 0
	}
	rest := suffix[close+2:]
	end := strings.IndexByte(rest, ')')
	if end < 0 {
		return nil, 0
	}
	consumed := close + 2 + end + 1
	target := strings.TrimSpace(rest[:end])
	if target == "" || strings.Contains(target, "://") || asciiPrefix(target, "mailto:") || asciiPrefix(target, "tel:") {
		return nil, consumed
	}
	target = strings.TrimSpace(strings.TrimRight(strings.TrimLeft(target, "<"), ">"))
	if path, _, title := strings.Cut(target, " \""); title {
		target = strings.TrimSpace(path)
	}
	if strings.HasPrefix(target, "#") {
		return nil, consumed
	}
	path, anchor, _ := strings.Cut(target, "#")
	path = percentDecode(path)
	if strings.TrimSpace(path) == "" {
		return nil, consumed
	}
	return &Link{RawTarget: path, Kind: "md", Anchor: optional(anchor), Alias: optional(suffix[1:close])}, consumed
}

func asciiPrefix(value, prefix string) bool {
	return len(value) >= len(prefix) && strings.EqualFold(value[:len(prefix)], prefix)
}

func percentDecode(source string) string {
	if !strings.Contains(source, "%") {
		return source
	}
	var decoded strings.Builder
	decoded.Grow(len(source))
	for i := 0; i < len(source); i++ {
		if source[i] == '%' && i+2 < len(source) {
			if value, err := url.PathUnescape(source[i : i+3]); err == nil {
				decoded.WriteString(value)
				i += 2
				continue
			}
		}
		decoded.WriteByte(source[i])
	}
	if result := decoded.String(); utf8.ValidString(result) {
		return result
	}
	return source
}
