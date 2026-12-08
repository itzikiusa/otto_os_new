// Package accounting compares already collected daily usage without reading provider data.
package accounting

import (
	"sort"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

type Totals struct {
	Input  uint64  `json:"input_tokens"`
	Output uint64  `json:"output_tokens"`
	Read   uint64  `json:"cache_read_tokens"`
	Write  uint64  `json:"cache_write_tokens"`
	Total  uint64  `json:"total_tokens"`
	Cost   float64 `json:"cost_usd"`
}

func (t *Totals) add(other Totals) {
	t.Input += other.Input
	t.Output += other.Output
	t.Read += other.Read
	t.Write += other.Write
	t.Total += other.Total
	t.Cost += other.Cost
}

type OurCell struct {
	Day      string `json:"day"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Totals
}

type TheirCell struct {
	Day    string `json:"day"`
	Model  string `json:"model"`
	Totals Totals `json:"totals"`
}

type Row struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Ours     Totals `json:"ours"`
	Theirs   Totals `json:"theirs"`
}

type Day struct {
	Day    string `json:"day"`
	Ours   Totals `json:"ours"`
	Theirs Totals `json:"theirs"`
}

type Comparison struct {
	Rows   []Row  `json:"rows"`
	Daily  []Day  `json:"daily"`
	Ours   Totals `json:"totals_ours"`
	Theirs Totals `json:"totals_theirs"`
}

// Compare uses the first seen Otto provider for a model, matching the
// existing report. Unmatched models get the same inferred provider label.
func Compare(ours []OurCell, theirs []TheirCell) Comparison {
	models := make(map[string]*Row)
	days := make(map[string]*Day)
	result := Comparison{Rows: make([]Row, 0), Daily: make([]Day, 0)}
	modelRow := func(model, provider string) *Row {
		row := models[model]
		if row == nil {
			row = &Row{Model: model, Provider: provider}
			models[model] = row
		}
		return row
	}
	dayRow := func(day string) *Day {
		row := days[day]
		if row == nil {
			row = &Day{Day: day}
			days[day] = row
		}
		return row
	}
	for _, item := range ours {
		modelRow(item.Model, item.Provider).Ours.add(item.Totals)
		dayRow(item.Day).Ours.add(item.Totals)
		result.Ours.add(item.Totals)
	}
	for _, item := range theirs {
		row, exists := models[item.Model]
		if !exists {
			row = modelRow(item.Model, inferProvider(item.Model))
		}
		row.Theirs.add(item.Totals)
		dayRow(item.Day).Theirs.add(item.Totals)
		result.Theirs.add(item.Totals)
	}
	for _, row := range models {
		result.Rows = append(result.Rows, *row)
	}
	sort.Slice(result.Rows, func(i, j int) bool {
		a, b := result.Rows[i], result.Rows[j]
		sizeA, sizeB := max(a.Ours.Total, a.Theirs.Total), max(b.Ours.Total, b.Theirs.Total)
		if sizeA == sizeB {
			return a.Model < b.Model
		}
		return sizeA > sizeB
	})
	for _, row := range days {
		result.Daily = append(result.Daily, *row)
	}
	sort.Slice(result.Daily, func(i, j int) bool { return result.Daily[i].Day < result.Daily[j].Day })
	return result
}

func inferProvider(model string) string {
	model = cases.Lower(language.Und).String(model)
	for _, family := range []string{"claude", "opus", "sonnet", "haiku", "fable", "mythos"} {
		if strings.Contains(model, family) {
			return "claude"
		}
	}
	return "untracked"
}
