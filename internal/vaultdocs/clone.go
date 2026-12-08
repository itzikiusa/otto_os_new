package vaultdocs

func cloneString(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
func cloneFindings(v []Finding) []Finding {
	out := append([]Finding{}, v...)
	for i := range out {
		out[i].Evidence = append([]FindingEvidence{}, out[i].Evidence...)
		for j := range out[i].Evidence {
			e := &out[i].Evidence[j]
			e.RepoPath = cloneString(e.RepoPath)
			e.DocPath = cloneString(e.DocPath)
			e.Section = cloneString(e.Section)
			if e.Line != nil {
				v := *e.Line
				e.Line = &v
			}
		}
	}
	return out
}
func cloneReviewers(v []Reviewer) []Reviewer {
	out := append([]Reviewer{}, v...)
	for i := range out {
		r := &out[i]
		r.Model = cloneString(r.Model)
		r.Focus = cloneString(r.Focus)
		r.SessionID = cloneString(r.SessionID)
		r.Error = cloneString(r.Error)
		r.Findings = cloneFindings(r.Findings)
	}
	return out
}
func cloneRun(r Run) Run {
	r.Agents = append([]Agent{}, r.Agents...)
	for i := range r.Agents {
		a := &r.Agents[i]
		a.Model = cloneString(a.Model)
		a.SessionID = cloneString(a.SessionID)
		a.Error = cloneString(a.Error)
		a.Drafts = append([]string{}, a.Drafts...)
	}
	r.Summarizer.Model = cloneString(r.Summarizer.Model)
	r.Summarizer.SessionID = cloneString(r.Summarizer.SessionID)
	r.Summarizer.Error = cloneString(r.Summarizer.Error)
	r.Review.Outcome = cloneString(r.Review.Outcome)
	r.Review.Reviewers = cloneReviewers(r.Review.Reviewers)
	r.Review.Rounds = append([]ReviewRound{}, r.Review.Rounds...)
	for i := range r.Review.Rounds {
		v := &r.Review.Rounds[i]
		v.Reviewers = cloneReviewers(v.Reviewers)
		v.Revision.SessionID = cloneString(v.Revision.SessionID)
		v.Revision.Error = cloneString(v.Revision.Error)
		v.Revision.ChangedPaths = append([]string{}, v.Revision.ChangedPaths...)
	}
	r.Written = append([]string{}, r.Written...)
	r.Error = cloneString(r.Error)
	r.FinishedAt = cloneString(r.FinishedAt)
	return r
}
