package proof

func ComputeDoneContract(pack Pack, arts []Artifact, policy DoneContractPolicy) DoneContract {
	code := pack.WorkItemKind == WorkItemSession || pack.WorkItemKind == WorkItemGoalLoop || pack.WorkItemKind == WorkItemTask
	nonempty := len(arts) > 0
	noFailures := nonempty && !anyFailed(arts)
	reviewOK := hasKind(arts, ArtifactReview)
	prOK := hasKind(arts, ArtifactPrCheck)
	uiOK, dataOK := false, false
	for _, a := range arts {
		if a.Kind == ArtifactReview && a.Status == ArtifactFailed {
			reviewOK = false
		}
		if a.Kind == ArtifactPrCheck && a.Status == ArtifactFailed {
			prOK = false
		}
		if a.Kind.IsMedia() && a.Status != ArtifactFailed {
			uiOK = true
		}
		if (a.Kind == ArtifactDb || a.Kind == ArtifactApi || a.Kind == ArtifactKafka) && a.Status == ArtifactPassed {
			dataOK = true
		}
	}
	items := []ContractItem{}
	add := func(key, label string, required, satisfied bool, weight uint8, yes, no string) {
		detail := no
		if satisfied {
			detail = yes
		}
		items = append(items, ContractItem{key, label, required, satisfied, weight, detail})
	}
	add("diff", "Code diff captured", code, hasKind(arts, ArtifactDiff), 15, "diff present", "no diff artifact")
	add("tests", "Tests passed", code || policy.RequireTest, passingTest(arts), 25, "passing test command", "no passing recognized test")
	noFailureDetail := "a failed artifact"
	if !nonempty {
		noFailureDetail = "no evidence yet"
	}
	add("no_failures", "No failed evidence", true, noFailures, 20, "nothing failed", noFailureDetail)
	add("ci", "CI green", policy.RequireCI, anyPassed(arts, ArtifactCI), 10, "CI passed", "no green CI")
	add("review", "Review resolved", pack.WorkItemKind == WorkItemReview || policy.RequireReview, reviewOK, 10, "review resolved", "no resolved review")
	add("pr_consistency", "PR matches change", policy.RequirePRConsistency, prOK, 10, "PR description consistent", "no passing PR check")
	add("ui_evidence", "UI screenshot/video", false, uiOK, 5, "UI media attached", "no UI evidence")
	add("data_evidence", "API/DB/Kafka verified", false, dataOK, 5, "data read verified", "no data evidence")
	add("self_review", "Agent self-review", false, hasKind(arts, ArtifactSelfReview), 5, "self-review present", "no self-review")
	add("human_approval", "Human approved", false, anyPassed(arts, ArtifactApproval), 5, "human approval recorded", "no human approval")
	out := DoneContract{Items: items}
	num, den := uint32(0), uint32(0)
	for _, i := range items {
		if i.Satisfied {
			out.Satisfied++
		}
		if i.Required {
			out.Required++
			den += uint32(i.Weight)
			if i.Satisfied {
				num += uint32(i.Weight)
			}
		}
	}
	if den == 0 {
		for _, i := range items {
			den += uint32(i.Weight)
			if i.Satisfied {
				num += uint32(i.Weight)
			}
		}
	}
	den = max(den, 1)
	out.Score = uint8((num*100 + den/2) / den)
	if pack.WaivedBy != nil {
		out.Score = 100
	}
	return out
}
