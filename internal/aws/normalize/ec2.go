// Package normalize contains pure normalizers for the source AWS JSON values.
// CLI decoding supplies maps, slices and json.Number; no provider runs here.
package normalize

import (
	"encoding/json"
	"strconv"
	"strings"

	"otto/internal/core"
)

type EC2Instance struct {
	InstanceID   string            `json:"instance_id"`
	Name         *string           `json:"name"`
	State        string            `json:"state"`
	InstanceType *string           `json:"type"`
	AZ           *string           `json:"az"`
	PrivateIP    *string           `json:"private_ip"`
	PublicIP     *string           `json:"public_ip"`
	LaunchTime   *string           `json:"launch_time"`
	Platform     *string           `json:"platform"`
	VPCID        *string           `json:"vpc_id"`
	SubnetID     *string           `json:"subnet_id"`
	Tags         map[string]string `json:"tags"`
}
type EC2InstancesResp struct {
	Instances []EC2Instance `json:"instances"`
}
type EC2Detail struct {
	EC2Instance
	Raw any `json:"raw"`
}
type EC2Query struct {
	Region *string `json:"region"`
	State  *string `json:"state"`
	Q      *string `json:"q"`
}
type StateChangeResp struct {
	PreviousState string `json:"previous_state"`
	CurrentState  string `json:"current_state"`
}
type PowerAction string

const (
	PowerStart  PowerAction = "start"
	PowerStop   PowerAction = "stop"
	PowerReboot PowerAction = "reboot"
)

func ParsePowerAction(s string) (PowerAction, bool) {
	switch PowerAction(s) {
	case PowerStart, PowerStop, PowerReboot:
		return PowerAction(s), true
	}
	return "", false
}
func (a PowerAction) String() string { return string(a) }

func awsValueField(v any, k string) any {
	if m, ok := v.(map[string]any); ok {
		return m[k]
	}
	return nil
}
func awsString(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}
func awsStringField(v any, k string) *string { return awsString(awsValueField(v, k)) }
func awsArray(v any) []any                   { a, _ := v.([]any); return a }
func awsTagMap(v any) map[string]string {
	out := map[string]string{}
	for _, tag := range awsArray(v) {
		if key := awsStringField(tag, "Key"); key != nil {
			value := ""
			if s := awsStringField(tag, "Value"); s != nil {
				value = *s
			}
			out[*key] = value
		}
	}
	return out
}
func awsDefault(v *string, fallback string) string {
	if v != nil {
		return *v
	}
	return fallback
}
func awsASCIILower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func awsMatches(q string, fields ...*string) bool {
	q = awsASCIILower(q)
	if q == "" {
		return true
	}
	for _, f := range fields {
		if f != nil && strings.Contains(awsASCIILower(*f), q) {
			return true
		}
	}
	return false
}
func awsASCIILetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func awsASCIIDigit(c byte) bool  { return c >= '0' && c <= '9' }

// as_u64 never converts an F64 Number, even when the floating value is integral.
// Native integer Go values are the equivalent JSON integer representation;
// float32/64 and all nonnumeric values are rejected.
func awsU64(v any) *uint64 {
	var n uint64
	switch v := v.(type) {
	case json.Number:
		s := string(v)
		if s == "" || len(s) > 1 && s[0] == '0' {
			return nil
		}
		for i := 0; i < len(s); i++ {
			if !awsASCIIDigit(s[i]) {
				return nil
			}
		}
		var e error
		n, e = strconv.ParseUint(s, 10, 64)
		if e != nil {
			return nil
		}
	case uint64:
		n = v
	case uint:
		n = uint64(v)
	case uint32:
		n = uint64(v)
	case uint16:
		n = uint64(v)
	case uint8:
		n = uint64(v)
	case int64:
		if v < 0 {
			return nil
		}
		n = uint64(v)
	case int:
		if v < 0 {
			return nil
		}
		n = uint64(v)
	case int32:
		if v < 0 {
			return nil
		}
		n = uint64(v)
	case int16:
		if v < 0 {
			return nil
		}
		n = uint64(v)
	case int8:
		if v < 0 {
			return nil
		}
		n = uint64(v)
	default:
		return nil
	}
	return &n
}
func NormalizeEC2Instance(v any) *EC2Instance {
	id := awsStringField(v, "InstanceId")
	if id == nil {
		return nil
	}
	tags := awsTagMap(awsValueField(v, "Tags"))
	var name *string
	if value, ok := tags["Name"]; ok {
		name = &value
	}
	platform := awsStringField(v, "PlatformDetails")
	if platform == nil {
		platform = awsStringField(v, "Platform")
	}
	return &EC2Instance{InstanceID: *id, Name: name, State: awsDefault(awsStringField(awsValueField(v, "State"), "Name"), "unknown"), InstanceType: awsStringField(v, "InstanceType"), AZ: awsStringField(awsValueField(v, "Placement"), "AvailabilityZone"), PrivateIP: awsStringField(v, "PrivateIpAddress"), PublicIP: awsStringField(v, "PublicIpAddress"), LaunchTime: awsStringField(v, "LaunchTime"), Platform: platform, VPCID: awsStringField(v, "VpcId"), SubnetID: awsStringField(v, "SubnetId"), Tags: tags}
}
func NormalizeEC2Instances(v any) []EC2Instance {
	out := []EC2Instance{}
	for _, r := range awsArray(awsValueField(v, "Reservations")) {
		for _, i := range awsArray(awsValueField(r, "Instances")) {
			if row := NormalizeEC2Instance(i); row != nil {
				out = append(out, *row)
			}
		}
	}
	return out
}
func EC2MatchesQuery(i EC2Instance, q string) bool {
	return awsMatches(q, &i.InstanceID, i.Name, i.PrivateIP, i.PublicIP, i.InstanceType)
}
func NormalizeStateChange(v any, key string) *StateChangeResp {
	items := awsArray(awsValueField(v, key))
	if len(items) == 0 {
		return nil
	}
	previous := awsStringField(awsValueField(items[0], "PreviousState"), "Name")
	current := awsStringField(awsValueField(items[0], "CurrentState"), "Name")
	if previous == nil || current == nil {
		return nil
	}
	return &StateChangeResp{*previous, *current}
}
func ValidateInstanceID(id string) error {
	valid := strings.HasPrefix(id, "i-") && len(id) >= 10 && len(id) <= 19
	if valid {
		for i := 2; i < len(id); i++ {
			c := id[i]
			if !awsASCIIDigit(c) && !(c >= 'a' && c <= 'f') && !(c >= 'A' && c <= 'F') {
				valid = false
				break
			}
		}
	}
	if !valid {
		return core.Error{Kind: core.Invalid, Detail: "invalid instance id '" + id + "'"}
	}
	return nil
}

func (v EC2Instance) MarshalJSON() ([]byte, error) {
	type wire EC2Instance
	if v.Tags == nil {
		v.Tags = map[string]string{}
	}
	return json.Marshal(wire(v))
}
func (v EC2Detail) MarshalJSON() ([]byte, error) {
	type wire EC2Instance
	if v.Tags == nil {
		v.Tags = map[string]string{}
	}
	return json.Marshal(struct {
		wire
		Raw any `json:"raw"`
	}{wire(v.EC2Instance), v.Raw})
}
func (v EC2InstancesResp) MarshalJSON() ([]byte, error) {
	type wire EC2InstancesResp
	if v.Instances == nil {
		v.Instances = []EC2Instance{}
	}
	return json.Marshal(wire(v))
}
