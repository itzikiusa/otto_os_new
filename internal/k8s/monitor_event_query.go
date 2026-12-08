package k8s

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"otto/internal/core"
)

const MonitorTimestampUTC = "formatDateTime(ts, '%Y-%m-%dT%H:%i:%SZ', 'UTC')"

//go:embed monitor/query_sql/events_sql_in_namespaces.sql
var monitorEventsSQL string

func ParseMonitorWindow(s string) (time.Duration, error) {
	t := strings.TrimSpace(s)
	if t == "" {
		return 24 * time.Hour, nil
	}
	_, size := utf8.DecodeLastRuneInString(t)
	num, unit := t[:len(t)-size], t[len(t)-size:]
	bad := func(detail string) (time.Duration, error) { return 0, core.Error{Kind: core.Invalid, Detail: detail} }
	n, e := strconv.ParseInt(num, 10, 64)
	if e != nil || n <= 0 {
		return bad(fmt.Sprintf("bad window '%s'", s))
	}
	var scale int64
	switch unit {
	case "m":
		scale = 60
	case "h":
		scale = 3600
	case "d":
		scale = 86400
	default:
		return bad(fmt.Sprintf("bad window '%s' (use m/h/d)", s))
	}
	if n > 90*86400/scale {
		return bad("window must be at most 90d")
	}
	return time.Duration(n*scale) * time.Second, nil
}
func MonitorIdentOK(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, b := range []byte(s) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("_.:/-", rune(b))) {
			return false
		}
	}
	return true
}
func CheckMonitorIdent(name string, v *string) error {
	if v != nil && *v != "" && !MonitorIdentOK(*v) {
		return core.Error{Kind: core.Invalid, Detail: "bad " + name}
	}
	return nil
}
func (scope NSScope) SelectNamespaces(ns *string) *[]string {
	if ns != nil && strings.TrimSpace(*ns) != "" {
		v := []string{strings.TrimSpace(*ns)}
		return &v
	}
	return scope.NamespaceList()
}
func MonitorSQLOptionalFilter(col string, v *string) string {
	if v == nil || *v == "" {
		return ""
	}
	return " AND " + col + " = " + MonitorSQLString(*v)
}
func MonitorSQLNamespaces(namespaces *[]string) string {
	if namespaces == nil {
		return ""
	}
	if len(*namespaces) == 0 {
		return " AND 0"
	}
	quoted := make([]string, len(*namespaces))
	for index, name := range *namespaces {
		quoted[index] = MonitorSQLString(name)
	}
	return " AND namespace IN (" + strings.Join(quoted, ", ") + ")"
}
func MonitorSQLTimeRange(back, until int64) string {
	q := fmt.Sprintf("ts >= now() - INTERVAL %d SECOND", back)
	if until > 0 {
		q += fmt.Sprintf(" AND ts < now() - INTERVAL %d SECOND", until)
	}
	return q
}
func MonitorEventsSQL(cluster string, namespaces *[]string, window time.Duration, class, workload *string, limit uint32) string {
	kind := " AND kind IN ('restart', 'churn', 'version')"
	if class != nil && *class != "" {
		switch *class {
		case "k8s_event":
			kind = " AND kind = 'k8s_event'"
		case "version":
			kind = " AND kind = 'version'"
		default:
			kind = " AND kind IN ('restart', 'churn') AND class = " + MonitorSQLString(*class)
		}
	}
	return strings.NewReplacer("{ts_utc}", MonitorTimestampUTC, "{cid}", MonitorSQLString(cluster), "{range}", MonitorSQLTimeRange(int64(window/time.Second), 0), "{kind}", kind, "{wl}", MonitorSQLOptionalFilter("workload", workload), "{ns}", MonitorSQLNamespaces(namespaces), "{limit}", fmt.Sprint(min(1000, max(1, limit)))).Replace(monitorEventsSQL)
}
