package designhall

import (
	"strings"
	"testing"
)

func TestBlenderPythonLiteralsSource(t *testing.T) {
	for _, v := range [][2]string{{"plain", `"plain"`}, {"a\"b\\c\nd", `"a\"b\\c\nd"`}, {"x\x01y", `"x\x01y"`}} {
		if got := blenderPythonString(v[0]); got != v[1] {
			t.Fatalf("%q want %q", got, v[1])
		}
	}
	for _, v := range []struct {
		n float64
		s string
	}{{1, "1.0"}, {.5, "0.5"}, {-90, "-90.0"}} {
		if got := blenderNumber(v.n); got != v.s {
			t.Fatal(got)
		}
	}
	if blenderVector([3]float64{0, .5, 0}) != "(0.0, 0.5, 0.0)" {
		t.Fatal("vector")
	}
}
func TestBlenderScriptSourceGolden(t *testing.T) {
	scene, e := ParseScene3D([]byte("{\n            \"type\": \"otto-scene3d\", \"version\": 1,\n            \"background\": \"#000000\",\n            \"camera\": { \"position\": [0, 2, 5], \"target\": [0, 0, 0], \"fov\": 45 },\n            \"lights\": [\n                { \"id\": \"key\", \"type\": \"point\", \"position\": [1, 2, 3], \"intensity\": 2, \"color\": \"#ff0000\" },\n                { \"id\": \"amb\", \"type\": \"ambient\", \"intensity\": 0.25 }\n            ],\n            \"objects\": [\n                { \"id\": \"b\", \"name\": \"Crate \\\"A\\\"\", \"type\": \"box\", \"position\": [0, 0.5, 0], \"rotation\": [0, 45, 0],\n                  \"material\": { \"color\": \"#ffffff\", \"opacity\": 0.5, \"wireframe\": true } },\n                { \"id\": \"t\", \"type\": \"text\", \"text\": \"hi\\nthere\", \"position\": [1, 0, 0] }\n            ],\n            \"groups\": [ { \"id\": \"g\", \"children\": [\"b\", \"t\"] } ]\n        }"))
	if e != nil {
		t.Fatal(e)
	}
	py := ToBlenderScript(scene)
	if py != ToBlenderScript(scene) {
		t.Fatal("nondeterministic")
	}
	if !strings.HasPrefix(py, blenderPrelude) || !strings.HasSuffix(py, blenderEpilogue) {
		t.Fatal("fixed parts")
	}
	body := strings.TrimSuffix(strings.TrimPrefix(py, blenderPrelude), blenderEpilogue)
	if body != "set_world((0.0, 0.0, 0.0), 0.25)\nadd_camera((0.0, 2.0, 5.0), (0.0, 0.0, 0.0), 45.0)\nadd_light(\"key\", \"POINT\", (1.0, 2.0, 3.0), (0.0, 0.0, 0.0), 2.0, (1.0, 0.0, 0.0), True)\nadd_object(\"b\", \"Crate \\\"A\\\"\", \"box\", (0.0, 0.5, 0.0), (0.0, 45.0, 0.0), (1.0, 1.0, 1.0), dict(color=(1.0, 1.0, 1.0), metalness=0.0, roughness=0.6, opacity=0.5, emissive=(0.0, 0.0, 0.0), wireframe=True), text=\"\", visible=True)\nadd_object(\"t\", \"t\", \"text\", (1.0, 0.0, 0.0), (0.0, 0.0, 0.0), (1.0, 1.0, 1.0), dict(color=(0.796078431372549, 0.8352941176470589, 0.8823529411764706), metalness=0.0, roughness=0.6, opacity=1.0, emissive=(0.0, 0.0, 0.0), wireframe=False), text=\"hi\\nthere\", visible=True)\nadd_group(\"g\", \"g\", [\"b\", \"t\"])\n" {
		t.Fatalf("body mismatch\n%s", body)
	}
	for _, s := range []string{"scene.render.resolution_x = 1280", `"render.png"`, `"scene.glb"`, "--out"} {
		if !strings.Contains(py, s) {
			t.Fatal(s)
		}
	}
}
func TestBlenderSourceModelsNeverBecomeFileReferences(t *testing.T) {
	scene, e := ParseScene3D([]byte("{\n            \"type\": \"otto-scene3d\", \"version\": 1,\n            \"background\": \"#0f172a\", \"grid\": true,\n            \"camera\": { \"position\": [6, 5, 8], \"target\": [0, 1, 0], \"fov\": 50 },\n            \"lights\": [\n                { \"id\": \"sun\", \"type\": \"directional\", \"position\": [5, 10, 5], \"intensity\": 1.2, \"color\": \"#ffffff\", \"shadow\": true },\n                { \"id\": \"amb\", \"type\": \"ambient\", \"intensity\": 0.4 }\n            ],\n            \"objects\": [\n                { \"id\": \"floor\", \"name\": \"Floor\", \"type\": \"plane\", \"position\": [0, 0, 0], \"rotation\": [-90, 0, 0],\n                  \"scale\": [20, 20, 1], \"material\": { \"color\": \"#334155\", \"roughness\": 0.9 } },\n                { \"id\": \"crate\", \"name\": \"Crate\", \"type\": \"box\", \"position\": [0, 0.5, 0], \"rotation\": [0, 30, 0],\n                  \"scale\": [1, 1, 1], \"material\": { \"color\": \"#f59e0b\", \"metalness\": 0.1, \"roughness\": 0.6 } },\n                { \"id\": \"hero\", \"name\": \"Hero\", \"type\": \"gltf\", \"attachment_id\": \"01HXYZ\",\n                  \"position\": [2, 0, 0], \"rotation\": [0, 0, 0], \"scale\": [1, 1, 1] }\n            ],\n            \"groups\": [ { \"id\": \"props\", \"name\": \"Props\", \"children\": [\"crate\", \"hero\"] } ]\n        }"))
	if e != nil {
		t.Fatal(e)
	}
	py := ToBlenderScript(scene)
	if !strings.Contains(py, `add_object("hero", "Hero", "gltf"`) {
		t.Fatal("missing empty")
	}
	if strings.Contains(py, "01HXYZ") {
		t.Fatal("attachment path exposed")
	}
	scene, e = ParseScene3D([]byte("{\n            \"type\": \"otto-scene3d\", \"version\": 2,\n            \"background\": \"#f4f3fa\",\n            \"brand\": \"otto://design/brand01@approved\",\n            \"environment\": { \"preset\": \"studio-soft\", \"intensity\": 1.1, \"background\": true, \"rotation\": 30 },\n            \"camera\": { \"position\": [3, 2, 4], \"target\": [0, 1, 0], \"fov\": 35 },\n            \"cameras\": [ { \"id\": \"hero\", \"name\": \"Hero angle\", \"position\": [2.4, 1.6, 3], \"target\": [0, 1, 0], \"fov\": 30 } ],\n            \"turntable\": { \"enabled\": false, \"speed\": 18 },\n            \"lights\": [ { \"id\": \"key\", \"type\": \"directional\", \"position\": [3, 5, 2], \"intensity\": 1.4 } ],\n            \"objects\": [\n                { \"id\": \"card\", \"name\": \"Card\", \"type\": \"box\", \"radius\": 0.04,\n                  \"position\": [0, 1, 0], \"scale\": [1.6, 1, 0.03],\n                  \"material\": { \"preset\": \"glossy-plastic\", \"color\": \"token:color.violet\",\n                                \"roughness\": 0.35, \"clearcoat\": 1, \"clearcoat_roughness\": 0.1 } },\n                { \"id\": \"glass\", \"type\": \"sphere\",\n                  \"material\": { \"preset\": \"frosted-glass\", \"transmission\": 0.9, \"ior\": 1.45, \"thickness\": 0.4, \"sheen\": 0.2,\n                                \"emissive\": \"#000000\", \"emissive_intensity\": 2 } },\n                { \"id\": \"gift\", \"type\": \"gltf\", \"src\": \"otto://design/giftbox@v3\" }\n            ],\n            \"states\": [\n                { \"id\": \"idle\", \"name\": \"Idle\" },\n                { \"id\": \"flipped\", \"name\": \"Flipped\", \"duration_ms\": 500, \"easing\": \"ease-in-out\",\n                  \"overrides\": { \"card\": { \"rotation\": [0, 180, 0], \"color\": \"token:color.amber\", \"opacity\": 0.9 } } }\n            ],\n            \"default_state\": \"idle\"\n        }"))
	if e != nil {
		t.Fatal(e)
	}
	py = ToBlenderScript(scene)
	if strings.Contains(py, "token:") || strings.Contains(py, "otto://") {
		t.Fatal("references leaked")
	}
	if !strings.Contains(py, `add_object("gift", "gift", "gltf"`) {
		t.Fatal("gift")
	}
	if !strings.Contains(py, `add_object("card", "Card", "box", (0.0, 1.0, 0.0), (0.0, 0.0, 0.0), (1.6, 1.0, 0.03), dict(color=(0.796078431372549, 0.8352941176470589, 0.8823529411764706)`) {
		t.Fatal("token fallback")
	}
}

func TestBlenderShortHexSource(t *testing.T) {
	r, g, b := blenderRGB("#abc")
	if r != 170.0/255 || g != 187.0/255 || b != 204.0/255 {
		t.Fatal(r, g, b)
	}
}
