package accounting

import (
	"cmp"
	"math"
	"slices"
	"unicode/utf8"
)

type ReportGroup struct {
	OurCell
	Events uint64 `json:"events"`
}

type countedTotals struct {
	Totals
	Events uint64 `json:"events"`
}

func (totals *countedTotals) addGroup(group ReportGroup) {
	totals.add(group.Totals)
	totals.Events += group.Events
}

type reportDay struct {
	Day string `json:"day"`
	countedTotals
}

type reportMonth struct {
	Month string `json:"month"`
	countedTotals
}

type reportModel struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	countedTotals
}

type Report struct {
	Totals      Totals        `json:"totals"`
	Daily       []reportDay   `json:"daily"`
	Monthly     []reportMonth `json:"monthly"`
	Models      []reportModel `json:"models"`
	DailyModels []OurCell     `json:"daily_models"`
}

// RollupReport reaggregates the scoped ClickHouse scan. Accumulate each
// bucket in scan order, then sum the rounded daily costs in calendar order.
func RollupReport(groups []ReportGroup, dailyModels bool) Report {
	type modelKey struct{ provider, model string }
	days := make(map[string]countedTotals)
	months := make(map[string]countedTotals)
	models := make(map[modelKey]countedTotals)
	result := Report{DailyModels: make([]OurCell, 0)}
	for _, group := range groups {
		day := days[group.Day]
		day.addGroup(group)
		days[group.Day] = day
		month := monthKey(group.Day)
		monthly := months[month]
		monthly.addGroup(group)
		months[month] = monthly
		key := modelKey{group.Provider, group.Model}
		model := models[key]
		model.addGroup(group)
		models[key] = model
		if dailyModels && carriesUsage(group.Totals) {
			cell := group.OurCell
			cell.Cost = round6(cell.Cost)
			result.DailyModels = append(result.DailyModels, cell)
		}
	}
	result.Daily = make([]reportDay, 0, len(days))
	for day, totals := range days {
		totals.Cost = round6(totals.Cost)
		result.Daily = append(result.Daily, reportDay{Day: day, countedTotals: totals})
	}
	slices.SortFunc(result.Daily, func(a, b reportDay) int { return cmp.Compare(a.Day, b.Day) })
	for _, day := range result.Daily {
		result.Totals.add(day.Totals)
	}
	result.Totals.Cost = round6(result.Totals.Cost)
	result.Monthly = make([]reportMonth, 0, len(months))
	for month, totals := range months {
		totals.Cost = round6(totals.Cost)
		result.Monthly = append(result.Monthly, reportMonth{Month: month, countedTotals: totals})
	}
	slices.SortFunc(result.Monthly, func(a, b reportMonth) int { return cmp.Compare(a.Month, b.Month) })
	result.Models = make([]reportModel, 0, len(models))
	for key, totals := range models {
		if carriesUsage(totals.Totals) {
			totals.Cost = round6(totals.Cost)
			result.Models = append(result.Models, reportModel{Provider: key.provider, Model: key.model, countedTotals: totals})
		}
	}
	slices.SortFunc(result.Models, func(a, b reportModel) int {
		if order := cmp.Compare(b.Total, a.Total); order != 0 {
			return order
		}
		if order := cmp.Compare(b.Events, a.Events); order != 0 {
			return order
		}
		if order := cmp.Compare(a.Provider, b.Provider); order != 0 {
			return order
		}
		return cmp.Compare(a.Model, b.Model)
	})
	return result
}

func carriesUsage(total Totals) bool { return total.Total > 0 || total.Cost > 0 }

func round6(value float64) float64 { return math.Round(value*1e6) / 1e6 }

func monthKey(day string) string {
	if len(day) > 7 && utf8.RuneStart(day[7]) {
		return day[:7]
	}
	return day
}
