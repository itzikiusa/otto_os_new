package metrics

import (
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/chronotime"
	"otto/internal/serdejson"
)

type Unit string

const (
	Count       Unit = "count"
	Bytes       Unit = "bytes"
	Percent     Unit = "percent"
	Seconds     Unit = "seconds"
	Ms          Unit = "ms"
	CountPerSec Unit = "count_per_sec"
	BytesPerSec Unit = "bytes_per_sec"
)

var units = []string{"count", "bytes", "percent", "seconds", "ms", "count_per_sec", "bytes_per_sec"}

func (u Unit) MarshalJSON() ([]byte, error) {
	for _, valid := range units {
		if string(u) == valid {
			return json.Marshal(string(u))
		}
	}
	return nil, fmt.Errorf("invalid metrics unit")
}
func (u *Unit) UnmarshalJSON(raw []byte) error {
	s, e := serdejson.ParseEnum(raw, units)
	if e == nil {
		*u = Unit(s)
	}
	return e
}

type Query struct {
	Namespace    string  `json:"namespace"`
	DimName      *string `json:"dim_name"`
	DimValue     string  `json:"dim_value"`
	Range        *string `json:"range"`
	Region       *string `json:"region"`
	InstanceType *string `json:"instance_type"`
}

func (q *Query) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, serdejson.Schema{Name: "MetricsQuery", Fields: []serdejson.Field{{Name: "namespace", Kind: serdejson.String, Required: true}, {Name: "dim_name", Kind: serdejson.String, Nullable: true}, {Name: "dim_value", Kind: serdejson.String, Required: true}, {Name: "range", Kind: serdejson.String, Nullable: true}, {Name: "region", Kind: serdejson.String, Nullable: true}, {Name: "instance_type", Kind: serdejson.String, Nullable: true}}})
	if e != nil {
		return e
	}
	type plain Query
	var out plain
	canonical, e2 := json.Marshal(fields)
	if e2 != nil {
		return e2
	}
	if e2 = json.Unmarshal(canonical, &out); e2 != nil {
		return e2
	}
	*q = Query(out)
	return nil
}

type Point struct {
	T chronotime.Time `json:"t"`
	V *float64        `json:"v"`
}
type Series struct {
	ID      string   `json:"id"`
	Metric  string   `json:"metric"`
	Stat    string   `json:"stat"`
	Unit    Unit     `json:"unit"`
	Label   string   `json:"label"`
	Points  []Point  `json:"points"`
	Current *float64 `json:"current"`
	Min     *float64 `json:"min"`
	Max     *float64 `json:"max"`
	Sum     *float64 `json:"sum"`
	Avg     *float64 `json:"avg"`
}
type Response struct {
	Namespace     string          `json:"namespace"`
	DimName       string          `json:"dim_name"`
	DimValue      string          `json:"dim_value"`
	Range         Range           `json:"range"`
	PeriodSeconds uint32          `json:"period_seconds"`
	Start         chronotime.Time `json:"start"`
	End           chronotime.Time `json:"end"`
	Series        []Series        `json:"series"`
}

func finite(v *float64) *float64 {
	if v != nil && (math.IsInf(*v, 0) || math.IsNaN(*v)) {
		return nil
	}
	return v
}
func (p Point) MarshalJSON() ([]byte, error) {
	type plain Point
	v := plain(p)
	v.V = finite(v.V)
	return json.Marshal(v)
}
func (s Series) MarshalJSON() ([]byte, error) {
	type plain Series
	v := plain(s)
	v.Current = finite(v.Current)
	v.Min = finite(v.Min)
	v.Max = finite(v.Max)
	v.Sum = finite(v.Sum)
	v.Avg = finite(v.Avg)
	if v.Points == nil {
		v.Points = []Point{}
	}
	return json.Marshal(v)
}
func (r Response) MarshalJSON() ([]byte, error) {
	type plain Response
	v := plain(r)
	if v.Series == nil {
		v.Series = []Series{}
	}
	return json.Marshal(v)
}
