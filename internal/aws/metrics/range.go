package metrics

import (
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
)

type Range string

const (
	H1  Range = "1h"
	H6  Range = "6h"
	H24 Range = "24h"
	D7  Range = "7d"
	D30 Range = "30d"
)

func ParseRange(s string) (Range, bool) {
	r := Range(s)
	switch r {
	case H1, H6, H24, D7, D30:
		return r, true
	}
	return "", false
}
func (r Range) String() string { return string(r) }
func (r Range) Duration() chronotime.Delta {
	seconds := int64(3600)
	switch r {
	case H6:
		seconds = 21600
	case H24:
		seconds = 86400
	case D7:
		seconds = 604800
	case D30:
		seconds = 2592000
	}
	d, _ := chronotime.DeltaSeconds(seconds)
	return d
}
func (r Range) MarshalJSON() ([]byte, error) {
	if _, ok := ParseRange(string(r)); !ok {
		return nil, fmt.Errorf("invalid metrics range")
	}
	return json.Marshal(string(r))
}
func (r *Range) UnmarshalJSON(raw []byte) error {
	s, e := serdejson.ParseEnum(raw, []string{"1h", "6h", "24h", "7d", "30d"})
	if e == nil {
		*r = Range(s)
	}
	return e
}
func MinPeriodForAge(age chronotime.Delta) uint32 {
	over := func(seconds int64) bool {
		return age.NumSeconds() > seconds || age.NumSeconds() == seconds && age.SubsecNanos() > 0
	}
	if over(63 * 86400) {
		return 3600
	}
	if over(15 * 86400) {
		return 300
	}
	return 60
}
func PeriodFor(r Range) uint32 {
	base := uint32(60)
	switch r {
	case H6, H24:
		base = 300
	case D7, D30:
		base = 3600
	}
	return max(base, MinPeriodForAge(r.Duration()))
}

// Align has the source positive-period precondition. Zero is a programming
// error; source alignment divides by zero before constructing any grid.
func Align(t chronotime.Time, period uint32) chronotime.Time {
	p := int64(period)
	r := t.Unix() % p
	if r < 0 {
		r += p
	}
	out, e := chronotime.FromUnix(t.Unix()-r, 0)
	if e != nil {
		return t
	}
	return out
}
func ValidateDimensionValue(v string) error {
	alnum := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' }
	valid := len(v) > 0 && len(v) <= 256 && alnum(v[0])
	if valid {
		for i := 0; i < len(v); i++ {
			b := v[i]
			if !alnum(b) && b != '-' && b != '_' && b != '.' {
				valid = false
				break
			}
		}
	}
	if !valid {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("invalid dimension value '%s'", v)}
	}
	return nil
}
func Resolve(q Query) (Namespace, Range, error) {
	ns, ok := ParseNamespace(q.Namespace)
	if !ok {
		return "", "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown namespace '%s' (AWS/SQS, AWS/EC2 or AWS/RDS)", q.Namespace)}
	}
	if q.DimName != nil && *q.DimName != "" && *q.DimName != ns.Dimension() {
		return "", "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("dim_name for %s must be %s", ns.String(), ns.Dimension())}
	}
	if e := ValidateDimensionValue(q.DimValue); e != nil {
		return "", "", e
	}
	r := H1
	if q.Range != nil && *q.Range != "" {
		var valid bool
		r, valid = ParseRange(*q.Range)
		if !valid {
			return "", "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown range '%s' (1h|6h|24h|7d|30d)", *q.Range)}
		}
	}
	return ns, r, nil
}
func CommandArgs(queryFile string, start, end chronotime.Time) []string {
	secs := func(t chronotime.Time) string {
		n := uint32(0)
		if t.LeapSecond() {
			n = 1000000000
		}
		v, e := chronotime.FromUnix(t.Unix(), n)
		if e != nil {
			panic(e)
		}
		b, _ := v.MarshalText()
		return string(b)
	}
	return []string{"cloudwatch", "get-metric-data", "--metric-data-queries", "file://" + queryFile, "--start-time", secs(start), "--end-time", secs(end), "--scan-by", "TimestampAscending"}
}
