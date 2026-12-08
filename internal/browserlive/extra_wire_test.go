package browserlive

import (
	"encoding/json"
	"testing"
)

func TestExtraNestedWire(t *testing.T) {
	b, e := json.Marshal(DefaultViewport())
	eq(t, e, nil)
	eq(t, string(b), `{"width":1280,"height":800,"device_scale_factor":1.0}`)
}
func TestExtraFunctionKeyUnsignedParse(t *testing.T) { eq(t, VirtualKeyCode("F+1"), up(112)) }
func TestExtraOpaqueBlobOrigin(t *testing.T)         { eq(t, DisplayOrigin("blob:nonsense"), "null") }
