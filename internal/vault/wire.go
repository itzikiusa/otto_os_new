package vault

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type ContentIndexStatus uint8

const (
	ContentFull ContentIndexStatus = iota
	ContentSizeLimited
)

func (c ContentIndexStatus) String() string {
	if c == ContentSizeLimited {
		return "size_limited"
	}
	return "full"
}
func (c ContentIndexStatus) MarshalJSON() ([]byte, error) {
	if c > ContentSizeLimited {
		return nil, fmt.Errorf("invalid content index status")
	}
	return json.Marshal(c.String())
}
func (c *ContentIndexStatus) UnmarshalJSON(raw []byte) error {
	var s string
	if string(raw) == "null" {
		return fmt.Errorf("expected content index status")
	}
	if e := json.Unmarshal(raw, &s); e != nil {
		return e
	}
	switch s {
	case "full":
		*c = ContentFull
	case "size_limited":
		*c = ContentSizeLimited
	default:
		return fmt.Errorf("unknown content index status %q", s)
	}
	return nil
}

const (
	TypeUntyped          = "untyped"
	TypeGhost            = "unresolved"
	TypeTag              = "tag"
	ServiceRoot          = "/"
	ServiceGhost         = "unresolved"
	ServiceTags          = "tags"
	NodeGhost      uint8 = 1
	NodeTag        uint8 = 2
	NodeReserved   uint8 = 4
	NodeAttachment uint8 = 8
)

func (v VaultRevisionDetail) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		VaultRevision
		Before *string `json:"before"`
		After  string  `json:"after"`
	}{v.Revision, v.Before, v.After})
}
func (v *VaultRevisionDetail) UnmarshalJSON(raw []byte) error {
	var wire struct {
		VaultRevision
		Before *string `json:"before"`
		After  string  `json:"after"`
	}
	if e := json.Unmarshal(raw, &wire); e != nil {
		return e
	}
	v.Revision, v.Before, v.After = wire.VaultRevision, wire.Before, wire.After
	return nil
}
func nonnil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}
func (v GraphPayload) MarshalJSON() ([]byte, error) {
	type plain GraphPayload
	flags := make([]uint16, len(v.Flags))
	for i, f := range v.Flags {
		flags[i] = uint16(f)
	}
	v.Paths = nonnil(v.Paths)
	v.Titles = nonnil(v.Titles)
	v.Types = nonnil(v.Types)
	v.TypeLabels = nonnil(v.TypeLabels)
	v.Services = nonnil(v.Services)
	v.ServiceLabels = nonnil(v.ServiceLabels)
	v.TagOff = nonnil(v.TagOff)
	v.TagIDs = nonnil(v.TagIDs)
	v.TagLabels = nonnil(v.TagLabels)
	v.Edges = nonnil(v.Edges)
	return json.Marshal(struct {
		plain
		Flags []uint16 `json:"flags"`
	}{plain(v), flags})
}

type sourceF32 float32

func (v sourceF32) MarshalJSON() ([]byte, error) {
	f := float64(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return []byte("null"), nil
	}
	s := strconv.FormatFloat(f, 'e', -1, 32)
	i := strings.IndexByte(s, 'e')
	exp, _ := strconv.Atoi(s[i+1:])
	if exp >= -5 && exp <= 15 {
		s = strconv.FormatFloat(f, 'f', -1, 32)
		if !strings.ContainsRune(s, '.') {
			s += ".0"
		}
	} else {
		e := strconv.Itoa(exp)
		if exp >= 0 {
			e = "+" + e
		}
		s = s[:i] + "e" + e
	}
	return []byte(s), nil
}
func (v SearchHit) MarshalJSON() ([]byte, error) {
	type plain SearchHit
	return json.Marshal(struct {
		plain
		Score sourceF32 `json:"score"`
	}{plain(v), sourceF32(v.Score)})
}
func (v SwitchHit) MarshalJSON() ([]byte, error) {
	type plain SwitchHit
	return json.Marshal(struct {
		plain
		Score sourceF32 `json:"score"`
	}{plain(v), sourceF32(v.Score)})
}
