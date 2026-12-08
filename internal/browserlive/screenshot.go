package browserlive

import (
	"encoding/json"
	"math"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

const MaxCapturePX float64 = 16384

type ScreenshotMode string

const (
	ScreenshotViewport ScreenshotMode = "viewport"
	ScreenshotFullPage ScreenshotMode = "full_page"
	ScreenshotElement  ScreenshotMode = "element"
)

var screenshotModes = []string{"viewport", "full_page", "element"}

func (m *ScreenshotMode) UnmarshalJSON(raw []byte) error {
	s, e := serdejson.ParseEnum(raw, screenshotModes)
	if e != nil {
		return e
	}
	*m = ScreenshotMode(s)
	return nil
}

type ImageFormat string

const (
	ImagePNG  ImageFormat = "png"
	ImageJPEG ImageFormat = "jpeg"
)

var imageFormats = []string{"png", "jpeg"}

func (f *ImageFormat) UnmarshalJSON(raw []byte) error {
	s, e := serdejson.ParseEnum(raw, imageFormats)
	if e != nil {
		return e
	}
	*f = ImageFormat(s)
	return nil
}
func (f ImageFormat) MIME() string {
	if f == ImageJPEG {
		return "image/jpeg"
	}
	return "image/png"
}

type ScreenshotRequest struct {
	Mode     ScreenshotMode `json:"mode"`
	Selector *string        `json:"selector"`
	Format   ImageFormat    `json:"format"`
	Quality  *uint8         `json:"quality"`
}

func DefaultScreenshotRequest() ScreenshotRequest {
	return ScreenshotRequest{Mode: ScreenshotViewport, Format: ImagePNG}
}
func (r *ScreenshotRequest) UnmarshalJSON(raw []byte) error {
	v, e := serdejson.Parse(raw, serdejson.Schema{Name: "ScreenshotRequest", Fields: []serdejson.Field{
		{Name: "mode", Kind: serdejson.Enum, Default: true, Variants: screenshotModes},
		{Name: "selector", Kind: serdejson.String, Default: true, Nullable: true},
		{Name: "format", Kind: serdejson.Enum, Default: true, Variants: imageFormats},
		{Name: "quality", Kind: serdejson.Uint8, Default: true, Nullable: true},
	}})
	if e != nil {
		return e
	}
	next := DefaultScreenshotRequest()
	if b := v["mode"]; present(b) {
		s, e := serdejson.ParseEnum(b, screenshotModes)
		if e != nil {
			return e
		}
		next.Mode = ScreenshotMode(s)
	}
	if b := v["format"]; present(b) {
		s, e := serdejson.ParseEnum(b, imageFormats)
		if e != nil {
			return e
		}
		next.Format = ImageFormat(s)
	}
	if b := v["selector"]; present(b) {
		var s string
		if e := json.Unmarshal(b, &s); e != nil {
			return e
		}
		next.Selector = &s
	}
	if b := v["quality"]; present(b) {
		var q uint8
		if e := json.Unmarshal(b, &q); e != nil {
			return e
		}
		next.Quality = &q
	}
	*r = next
	return nil
}

type Screenshot struct {
	Bytes []byte
	MIME  string
	URL   string
}
type Clip struct{ X, Y, Width, Height float64 }

func ScreenshotParams(format ImageFormat, quality *uint8, clip *Clip) *orderedjson.Object {
	p := orderedjson.New()
	image := "png"
	if format == ImageJPEG {
		image = "jpeg"
	}
	p.Set("format", image)
	if format == ImageJPEG {
		q := uint8(80)
		if quality != nil {
			q = *quality
		}
		p.Set("quality", max(uint8(1), min(uint8(100), q)))
	}
	if clip != nil {
		c := orderedjson.New()
		x, y := clip.X, clip.Y
		if math.IsNaN(x) || x < 0 {
			x = 0
		}
		if math.IsNaN(y) || y < 0 {
			y = 0
		}
		c.Set("x", x)
		c.Set("y", y)
		c.Set("width", math.Max(1, math.Min(MaxCapturePX, clip.Width)))
		c.Set("height", math.Max(1, math.Min(MaxCapturePX, clip.Height)))
		c.Set("scale", 1)
		p.Set("clip", c)
		p.Set("captureBeyondViewport", true)
	}
	return p
}
func ElementBoxExpr(selector string) string {
	sel, e := orderedjson.Marshal(selector)
	if e != nil {
		sel = []byte(`""`)
	}
	return "(function(){var e;try{e=document.querySelector(" + string(sel) + ");}catch(_){return null;}if(!e)return null;e.scrollIntoView({block:'nearest',inline:'nearest'});var r=e.getBoundingClientRect();return {x:r.left+window.scrollX,y:r.top+window.scrollY,w:r.width,h:r.height};})()"
}
func MetricsParams(v Viewport) *orderedjson.Object {
	p := orderedjson.New()
	p.Set("width", v.Width)
	p.Set("height", v.Height)
	p.Set("deviceScaleFactor", v.DeviceScaleFactor)
	p.Set("mobile", false)
	return p
}
