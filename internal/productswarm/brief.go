package productswarm

import (
	"context"
	"fmt"
	"otto/internal/productrepo"
	"otto/internal/textutil"
	"otto/internal/transcript"
	"strings"
)

const DiscoveryMissionFraming = "# DISCOVERY\n\nThis is a **DISCOVERY** task that runs **before** implementation planning. Do NOT write production code, do NOT open PRs. Investigate the story and report your findings. For each task, your report should cover, where relevant:\n- **Affected services / files** and the data flow involved\n- **Dependencies & integration points** (APIs, contracts, schemas)\n- **Risks & unknowns**\n- **Open questions** for stakeholders\n- **Prior art** / similar work already in the codebase\n- A **recommended approach**\n\n**Output contract:** post your findings to the board with `./otto-post` using `kind: discovery`, and publish the consolidated discovery report with `./otto-discovery-report <markdown>` (it is captured back into the story's discovery run).\n\n"

func RenderAttachmentsSection(data string, atts []productrepo.ProductAttachment) string {
	if len(atts) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("## Attachments\nOpen these with your file tools (Read). Images/mockups are at the absolute paths below.\n")
	for _, a := range atts {
		fmt.Fprintf(&out, "- %s (%s) — %s\n", a.Filename, a.Mime, transcript.LossyUTF8([]byte(transcript.JoinPath(data, a.StoragePath))))
	}
	out.WriteString("\n")
	return out.String()
}
func (s *Service) brief(ctx context.Context, story productrepo.ProductStory, atts []productrepo.ProductAttachment) string {
	var out strings.Builder
	out.WriteString(DiscoveryMissionFraming)
	fmt.Fprintf(&out, "## Story\n- **Title:** %s\n- **Key:** %s\n", story.Title, story.SourceKey)
	if strings.TrimSpace(story.URL) != "" {
		fmt.Fprintf(&out, "- **URL:** %s\n", story.URL)
	}
	if story.IssueType != nil {
		fmt.Fprintf(&out, "- **Type:** %s\n", *story.IssueType)
	}
	fmt.Fprintf(&out, "- **Stage:** %s\n\n## Body\n%s\n\n", story.Stage, s.goal(ctx, story))
	var context strings.Builder
	if v, e := s.repo.LatestVersionOfKind(ctx, story.ID, "analysis"); e == nil && v != nil {
		if body := strings.TrimSpace(v.BodyMD); body != "" {
			fmt.Fprintf(&context, "### Analysis (latest)\n%s\n\n", textutil.ClipChars(body, 1200))
		}
	}
	if notes, e := s.repo.ListNotes(ctx, story.ID); e == nil {
		selected := []string{}
		for _, n := range notes {
			if body := strings.TrimSpace(n.Body); body != "" {
				selected = append(selected, textutil.ClipChars(body, 200))
				if len(selected) == 10 {
					break
				}
			}
		}
		if len(selected) > 0 {
			context.WriteString("### Notes\n")
			for _, body := range selected {
				fmt.Fprintf(&context, "- %s\n", body)
			}
			context.WriteString("\n")
		}
	}
	if rows, e := s.repo.ListTranscripts(ctx, story.ID); e == nil {
		titles := []string{}
		for _, t := range rows {
			if title := strings.TrimSpace(t.Title); title != "" {
				titles = append(titles, title)
				if len(titles) == 15 {
					break
				}
			}
		}
		if len(titles) > 0 {
			context.WriteString("### Transcripts\n")
			for _, title := range titles {
				fmt.Fprintf(&context, "- %s\n", title)
			}
			context.WriteString("\n")
		}
	}
	if context.Len() > 0 {
		out.WriteString("## Context\n")
		out.WriteString(context.String())
	}
	out.WriteString(RenderAttachmentsSection(s.data, atts))
	return strings.TrimRight(out.String(), " \t\r\n\v\f\u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000")
}
