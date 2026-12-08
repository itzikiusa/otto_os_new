package gitservice

// CompleteDiffCounts fills missing provider counts without treating binary files
// as text. It preserves authoritative counts supplied by the forge.
func CompleteDiffCounts(response *DiffResponse) {
	for i := range response.Files {
		f := &response.Files[i]
		if f.IsBinary || f.Added != nil && f.Deleted != nil {
			continue
		}
		var added, deleted uint32
		for _, h := range f.Hunks {
			for _, line := range h.Lines {
				switch line.Origin {
				case "add":
					added++
				case "del":
					deleted++
				}
			}
		}
		f.Added = &added
		f.Deleted = &deleted
	}
	fillTotals(response)
}

// CappedDiffView selects files before charging display budgets, preserving the
// original patch fingerprints and counts without copying omitted hunk contents.
func CappedDiffView(source DiffResponse, options DiffOptions) DiffResponse {
	out := DiffResponse{Files: []FileDiff{}, RenamesIncomplete: copyDiffPointer(source.RenamesIncomplete)}
	lines, bytes := 0, 0
	exhausted := false
	for _, original := range source.Files {
		if options.Path != nil && original.Path != *options.Path && (original.OldPath == nil || *original.OldPath != *options.Path) && (options.OldPath == nil || original.OldPath == nil || *original.OldPath != *options.OldPath) {
			continue
		}
		f := original
		f.Hunks = []Hunk{}
		single := DiffResponse{Files: []FileDiff{f}}
		single.Files[0].Hunks = original.Hunks
		CompleteDiffCounts(&single)
		f.Added = copyDiffPointer(single.Files[0].Added)
		f.Deleted = copyDiffPointer(single.Files[0].Deleted)
		f.OldPath = copyDiffPointer(f.OldPath)
		f.TooLarge = copyDiffPointer(f.TooLarge)
		f.HunksOmitted = copyDiffPointer(f.HunksOmitted)
		f.Status = copyDiffPointer(f.Status)
		f.Language = copyDiffPointer(f.Language)
		if options.Summary {
			f.HunksOmitted = truePtr()
		} else if (f.TooLarge == nil || !*f.TooLarge) && (f.HunksOmitted == nil || !*f.HunksOmitted) {
			n, size := renderedResponse(DiffResponse{Files: []FileDiff{original}})
			caps := options.Caps
			if caps != nil && (n > caps.FileLines || size > caps.FileBytes) {
				f.TooLarge = truePtr()
				f.HunksOmitted = truePtr()
			} else if caps != nil && len(original.Hunks) > 0 && (exhausted || lines+n > caps.TotalLines || bytes+size > caps.TotalBytes) {
				exhausted = true
				f.HunksOmitted = truePtr()
			} else {
				lines += n
				bytes += size
				f.Hunks = make([]Hunk, len(original.Hunks))
				for i, hunk := range original.Hunks {
					f.Hunks[i] = hunk
					f.Hunks[i].Lines = append([]DiffLine{}, hunk.Lines...)
					for j, line := range f.Hunks[i].Lines {
						f.Hunks[i].Lines[j].OldLine = copyDiffPointer(line.OldLine)
						f.Hunks[i].Lines[j].NewLine = copyDiffPointer(line.NewLine)
					}
				}
			}
		}
		out.Files = append(out.Files, f)
	}
	if exhausted || source.Truncated != nil && *source.Truncated {
		out.Truncated = truePtr()
	}
	fillTotals(&out)
	return out
}

// ApproxDiffBytes matches the source parsed-PR memo's conservative line estimate.
func ApproxDiffBytes(response DiffResponse) int {
	size := 0
	for _, f := range response.Files {
		size += len(f.Path) + 128
		for _, h := range f.Hunks {
			for _, line := range h.Lines {
				size += len(line.Content) + 48
			}
		}
	}
	return size
}

func copyDiffPointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}
