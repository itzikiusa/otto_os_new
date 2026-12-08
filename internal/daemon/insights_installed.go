package daemon

import (
	"net/http"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/insightsarchive"
	"otto/internal/insightsroute"
)

// The installed worker implements bounded saved status and latest report previews.
// Other operations keep admission and request ownership until their runtimes are ported.
func composeInstalledInsights(admission insightsroute.Options, archive string, options insightsHostOptions) (insightsHTTPHandler, error) {
	admission.Serve = func(w http.ResponseWriter, r *http.Request, a auth.Context, b insightsroute.HTTPBinding, _ map[string]string) {
		switch b.Pattern {
		case "/api/v1/insights/reports":
			values, ok := insightsroute.ReportListQuery(w, r)
			if !ok {
				return
			}
			if options.ReadLatestReports != nil && insightsroute.LatestReportPreview(values) {
				if rows, ok := insightsarchive.ReadLatestReports(r.Context(), archive, options.ReadLatestReports); ok {
					insightsroute.SendJSON(w, r, 200, rows)
					return
				}
			}
		case "/api/v1/insights/report-status":
			values, ok := insightsroute.Query(w, r, map[string]string{"key": "required", "summary": "bool"})
			if !ok {
				return
			}
			key := values["key"].(string)
			if _, _, _, err := insightsarchive.ParseKey(key); err != nil {
				insightsroute.Problem(w, r, err)
				return
			}
			if summary, _ := values["summary"].(bool); summary && options.ReadSavedReport != nil {
				if report, ok := insightsarchive.ReadSavedReport(r.Context(), archive, key, options.ReadSavedReport); ok {
					insightsroute.SendJSON(w, r, 200, report)
					return
				}
			}
		case "/api/v1/insights/config":
			if b.Method == "PUT" {
				if _, ok := httpjson.Decode(w, r, insightsroute.ConfigSchema); !ok || !requireInsightsRoot(w, r, a) {
					return
				}
			}
		case "/api/v1/insights/run":
			if _, ok := httpjson.Decode(w, r, insightsroute.RunSchema); !ok || !requireInsightsRoot(w, r, a) {
				return
			}
		case "/api/v1/insights/runs/{id}/cancel":
			if !requireInsightsRoot(w, r, a) {
				return
			}
		}
		insightsroute.SendJSON(w, r, http.StatusNotImplemented, core.Problem{
			Code: "feature_disabled", Message: "Insights operation is unavailable in this edition",
		})
	}
	h, err := insightsroute.New(admission)
	if err != nil {
		return nil, err
	}
	return h, nil
}

func requireInsightsRoot(w http.ResponseWriter, r *http.Request, a auth.Context) bool {
	if err := insightsroute.RequireRoot(r, a); err != nil {
		insightsroute.Problem(w, r, err)
		return false
	}
	return true
}
