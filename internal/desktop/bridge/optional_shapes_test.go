package bridge

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestSourceOptionalCommandsTreatNonObjectValueAsAbsentArguments(t *testing.T) {
	for _, raw := range []string{`[]`, `["settings"]`, `1`, `true`, `"text"`, `null`, `{"Route":"settings"}`} {
		var optional OpenInOttoArgs
		if err := decodeRequired([]byte(raw), &optional); err != nil || optional.Route != nil {
			t.Errorf("optional %s: %+v %v", raw, optional, err)
		}
		var required PopoutArgs
		if err := decodeRequired([]byte(raw), &required, "route"); !errors.Is(err, ErrArguments) || !strings.Contains(err.Error(), "missing field route") {
			t.Errorf("required %s: %v", raw, err)
		}
	}
	for _, raw := range []string{`"\ud800"`, `["\udc00"]`, `1e9999`} {
		var optional OpenInOttoArgs
		if decodeRequired(json.RawMessage(raw), &optional) == nil {
			t.Errorf("invalid wholeValue accepted %s", raw)
		}
	}
}
