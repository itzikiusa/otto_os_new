package vault

import (
	"bytes"
	"context"
	"crypto/sha256"
	hexenc "encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"otto/internal/core"
)

type preparation struct{ admission, running chan struct{} }

func newPreparation() *preparation {
	return &preparation{make(chan struct{}, 4), make(chan struct{}, 2)}
}
func (p *preparation) acquire(ctx context.Context, wait bool) (func(), error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if wait {
		select {
		case p.admission <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	} else {
		select {
		case p.admission <- struct{}{}:
		default:
			return nil, core.Error{Kind: core.Conflict, Detail: "Vault indexing is busy; retry the operation"}
		}
	}
	select {
	case p.running <- struct{}{}:
		return func() { <-p.running; <-p.admission }, nil
	case <-ctx.Done():
		<-p.admission
		return nil, ctx.Err()
	}
}
func (p *preparation) bytes(ctx context.Context, rel string, raw []byte, mtimeNS int64) (PreparedNote, error) {
	release, e := p.acquire(ctx, false)
	if e != nil {
		return PreparedNote{}, e
	}
	defer release()
	raw = append([]byte(nil), raw...)
	return prepareReader(ctx, bytes.NewReader(raw), rel, mtimeNS)
}
func prepareReader(ctx context.Context, r io.Reader, rel string, mtimeNS int64) (PreparedNote, error) {
	hash := sha256.New()
	retained := []byte{}
	var size int64
	buffer := make([]byte, 64*1024)
	for {
		if ctx.Err() != nil {
			return PreparedNote{}, core.Error{Kind: core.Conflict, Detail: "note indexing canceled"}
		}
		n, e := r.Read(buffer)
		if n > 0 {
			_, _ = hash.Write(buffer[:n])
			size += int64(n)
			if size <= MaxFTSBytes {
				retained = append(retained, buffer[:n]...)
			} else {
				retained = nil
			}
		}
		if e != nil && !errors.Is(e, io.EOF) {
			return PreparedNote{}, dbError("read note", e)
		}
		if n == 0 || errors.Is(e, io.EOF) {
			break
		}
	}
	limited := size > MaxFTSBytes
	body := lossyUTF8(retained)
	var parsed ParsedNote
	if limited {
		parsed = ParsedNote{Frontmatter: json.RawMessage("null"), Tags: []string{}, Aliases: []string{}, Headings: []Heading{}, Links: []OutgoingLink{}}
	} else {
		parsed = ParseNote(body)
	}
	return materializeNote(rel, body, parsed, size, mtimeNS, hexenc.EncodeToString(hash.Sum(nil)), limited), nil
}

func materializeNote(rel, body string, parsed ParsedNote, size, mtimeNS int64, digest string, limited bool) PreparedNote {
	fm, _ := json.Marshal(parsed.Frontmatter)
	tags, _ := json.Marshal(parsed.Tags)
	aliases, _ := json.Marshal(parsed.Aliases)
	headings, _ := json.Marshal(parsed.Headings)
	base := asciiLower(basename(rel))
	row := NoteRow{Path: rel, Title: DeriveTitle(&parsed, rel), OKFType: parsed.OKFType, Description: parsed.Description, FrontmatterJSON: string(fm), TagsJSON: string(tags), AliasesJSON: string(aliases), HeadingsJSON: string(headings), WordCount: int64(parsed.WordCount), Size: size, MtimeNS: mtimeNS, Hash: digest, Reserved: base == "index.md" || base == "log.md", HasFrontmatter: parsed.HasFrontmatter, ParseError: parsed.ParseError}
	if limited {
		row.ContentIndexStatus = ContentSizeLimited
	}
	return PreparedNote{Row: row, Links: parsed.Links, Body: body}
}
func (n PreparedNote) Meta() NoteMeta {
	r := n.Row
	fm, e := jsonValue([]byte(r.FrontmatterJSON))
	if e != nil {
		fm = json.RawMessage("null")
	}
	return NoteMeta{Path: r.Path, Title: r.Title, OKFType: r.OKFType, Description: r.Description, Frontmatter: fm, Tags: stringsJSON(r.TagsJSON), Aliases: stringsJSON(r.AliasesJSON), Headings: headingsJSON(r.HeadingsJSON), WordCount: r.WordCount, Size: r.Size, Hash: r.Hash, Reserved: r.Reserved, HasFrontmatter: r.HasFrontmatter, ParseError: r.ParseError, ContentIndexStatus: r.ContentIndexStatus}
}
