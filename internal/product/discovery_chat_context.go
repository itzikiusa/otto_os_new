package product

import (
	"context"
	"os"
	"otto/internal/rustutf8"
	"strings"
	"unicode/utf8"
)

func (d *DiscoveryChat) assembleContext(ctx context.Context, sid string) string {
	story, e := d.repo().GetStory(ctx, sid)
	if e != nil {
		return ""
	}
	body := ""
	for _, kind := range []string{"suggested", "draft", "source"} {
		if v, e := d.repo().LatestVersionOfKind(ctx, sid, kind); e == nil && v != nil && strings.TrimSpace(v.BodyMD) != "" {
			body = v.BodyMD
			break
		}
	}
	if strings.TrimSpace(body) == "" {
		body = story.Title
	}
	attachments := []discoveryContextAttachment{}
	if rows, e := d.repo().ListAttachmentsForStory(ctx, sid); e == nil {
		for _, a := range rows {
			path, ok := confineDeletionJoin(d.options.DataDir, a.StoragePath)
			if !ok {
				continue
			}
			var inlined *string
			if discoveryTextMockup(a.Mime, a.Filename) {
				if raw, e := os.ReadFile(path); e == nil && utf8.Valid(raw) {
					text := discoveryTruncate(string(raw), discoveryAttachmentInlineCap)
					inlined = &text
				}
			}
			attachments = append(attachments, discoveryContextAttachment{a.Filename, a.Mime, rustutf8.Lossy([]byte(path)), inlined})
		}
	}
	var discovery *string
	if runs, e := d.repo().ListDiscoveryRunsForStory(ctx, sid); e == nil && len(runs) > 0 && runs[0].ReportMD != nil && strings.TrimSpace(*runs[0].ReportMD) != "" {
		discovery = runs[0].ReportMD
	}
	questions := []string{}
	if rows, e := d.repo().ListQuestions(ctx, sid); e == nil {
		for _, q := range rows {
			if q.Status == "open" {
				questions = append(questions, q.Text)
			}
		}
	}
	notes := []string{}
	if rows, e := d.repo().ListNotes(ctx, sid); e == nil {
		for _, n := range rows {
			notes = append(notes, n.Body)
		}
	}
	return formatDiscoveryContext(story.Title, body, attachments, discovery, questions, notes)
}
