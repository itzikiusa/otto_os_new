package browserlive

import (
	"encoding/json"
	"math"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func shotGet(o *orderedjson.Object, k string) any { x, _ := o.Get(k); return x }
func TestSourceScreenshotParams(t *testing.T) {
	p := ScreenshotParams(ImagePNG, bp8(10), nil)
	eq(t, shotGet(p, "format"), "png")
	_, ok := p.Get("quality")
	yes(t, !ok)
	_, ok = p.Get("clip")
	yes(t, !ok)
	p = ScreenshotParams(ImageJPEG, bp8(250), &Clip{X: -3, Y: 10, Width: 1280, Height: 99999})
	eq(t, shotGet(p, "quality"), uint8(100))
	c := shotGet(p, "clip").(*orderedjson.Object)
	eq(t, shotGet(c, "x"), float64(0))
	eq(t, shotGet(c, "height"), MaxCapturePX)
	eq(t, shotGet(p, "captureBeyondViewport"), true)
}
func bp8(v uint8) *uint8 { return &v }
func TestSourceElementSelectorEscaping(t *testing.T) {
	js := ElementBoxExpr(`a[href="x"]'); alert(1); ('`)
	yes(t, strings.Contains(js, `document.querySelector("a[href=\"x\"]'); alert(1); ('")`))
}
func TestSourceScreenshotDefaults(t *testing.T) {
	var r ScreenshotRequest
	eq(t, json.Unmarshal([]byte(`{}`), &r), nil)
	eq(t, r.Mode, ScreenshotViewport)
	eq(t, r.Format, ImagePNG)
	eq(t, json.Unmarshal([]byte(`{"mode":"full_page","format":"jpeg","quality":50}`), &r), nil)
	eq(t, r.Mode, ScreenshotFullPage)
	eq(t, r.Format.MIME(), "image/jpeg")
}
func TestSourceScreenshotMetrics(t *testing.T) {
	p := MetricsParams(Viewport{Width: 800, Height: 600, DeviceScaleFactor: 2})
	eq(t, shotGet(p, "width"), uint32(800))
	eq(t, shotGet(p, "deviceScaleFactor"), float64(2))
	eq(t, shotGet(p, "mobile"), false)
}
func TestExtraScreenshotWireStrict(t *testing.T) {
	for _, s := range []string{`null`, `{"mode":null}`, `{"format":null}`, `{"quality":256}`, `{"quality":-1}`, `{"quality":1.0}`, `{"selector":2}`, `{"mode":"viewport","mode":"element"}`, `{"mode":"bad"}`, `{"format":"webp"}`, `{"quality":"10"}`, `["viewport",null,"png",1,2]`} {
		var r ScreenshotRequest
		if json.Unmarshal([]byte(s), &r) == nil {
			t.Fatal("accepted malformed screenshot request", s)
		}
	}
	for _, s := range []string{`{"mode":{"full_page":null},"format":{"jpeg":null},"quality":255}`, `["element"]`, `{"selector":null,"quality":null}`, `{"ignored":{"any":[1,2]}}`} {
		var r ScreenshotRequest
		eq(t, json.Unmarshal([]byte(s), &r), nil)
	}
	var r ScreenshotRequest
	eq(t, json.Unmarshal([]byte(`{"format":"jpeg","quality":255}`), &r), nil)
	eq(t, json.Unmarshal([]byte(`{}`), &r), nil)
	eq(t, r.Mode, ScreenshotViewport)
	eq(t, r.Format, ImagePNG)
	eq(t, r.Quality, (*uint8)(nil))
}
func TestExtraScreenshotWireFloatAndClamp(t *testing.T) {
	p := ScreenshotParams(ImageJPEG, nil, &Clip{X: -1, Y: math.NaN(), Width: math.Inf(1), Height: 0})
	b, e := orderedjson.Marshal(p)
	eq(t, e, nil)
	eq(t, string(b), `{"format":"jpeg","quality":80,"clip":{"x":0.0,"y":0.0,"width":16384.0,"height":1.0,"scale":1},"captureBeyondViewport":true}`)
	b, e = orderedjson.Marshal(ScreenshotParams(ImagePNG, bp8(0), &Clip{Width: math.NaN(), Height: 2}))
	eq(t, e, nil)
	yes(t, strings.Contains(string(b), `"width":null`))
	eq(t, ImagePNG.MIME(), "image/png")
	eq(t, ElementBoxExpr("<>&\u2028"), "(function(){var e;try{e=document.querySelector(\"<>&\u2028\");}catch(_){return null;}if(!e)return null;e.scrollIntoView({block:'nearest',inline:'nearest'});var r=e.getBoundingClientRect();return {x:r.left+window.scrollX,y:r.top+window.scrollY,w:r.width,h:r.height};})()")
}
