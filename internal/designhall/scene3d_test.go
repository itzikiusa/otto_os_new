package designhall

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func sceneFixture(t *testing.T, name string) map[string]any {
	t.Helper()
	b, e := os.ReadFile("testdata/scene3d-" + name + ".json")
	if e != nil {
		t.Fatal(e)
	}
	var v map[string]any
	if e = json.Unmarshal(b, &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func sceneBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func sceneObject(v map[string]any, i int) map[string]any {
	return v["objects"].([]any)[i].(map[string]any)
}
func sceneMap(v map[string]any, key string) map[string]any { return v[key].(map[string]any) }
func TestScene3DValidatesSpecAndEmpty(t *testing.T) {
	s, e := ParseScene3D(sceneBytes(t, sceneFixture(t, "v1")))
	if e != nil || len(s.Objects) != 3 || s.Objects[1].Kind != "box" {
		t.Fatal(s, e)
	}
	if _, e = ParseScene3D([]byte(EmptySceneJSON("Kiosk"))); e != nil {
		t.Fatal(e)
	}
}
func TestScene3DRejectsUnknownTypesBadNumbersUnsafeIDs(t *testing.T) {
	mutations := []func(map[string]any){func(d map[string]any) { sceneObject(d, 0)["type"] = "teapot" }, func(d map[string]any) { sceneObject(d, 1)["position"] = []any{0, "1", 0} }, func(d map[string]any) { sceneObject(d, 1)["position"] = []any{0, 1e300, 0} }, func(d map[string]any) { sceneObject(d, 1)["material"].(map[string]any)["roughness"] = 1.5 }, func(d map[string]any) { sceneObject(d, 2)["attachment_id"] = "../etc/passwd" }, func(d map[string]any) { sceneObject(d, 2)["attachment_id"] = nil }, func(d map[string]any) { sceneObject(d, 1)["attachment_id"] = "01HXYZ" }, func(d map[string]any) { sceneObject(d, 1)["id"] = "floor" }, func(d map[string]any) { d["groups"].([]any)[0].(map[string]any)["children"] = []any{"ghost"} }, func(d map[string]any) { d["background"] = "red" }, func(d map[string]any) { d["type"] = "otto-scene2d" }, func(d map[string]any) { sceneMap(d, "camera")["fov"] = 0 }}
	for i, mutate := range mutations {
		d := sceneFixture(t, "v1")
		mutate(d)
		if _, e := ParseScene3D(sceneBytes(t, d)); e == nil {
			t.Errorf("mutation%d accepted", i)
		}
	}
}
func TestScene3DRejectsOversizedDocuments(t *testing.T) {
	d := sceneFixture(t, "v1")
	objects := []any{}
	for i := 0; i <= 2000; i++ {
		objects = append(objects, map[string]any{"id": fmt.Sprintf("o%d", i), "type": "box"})
	}
	d["objects"] = objects
	d["groups"] = []any{}
	_, e := ParseScene3D(sceneBytes(t, d))
	if e == nil || !strings.Contains(e.Error(), "too many objects") {
		t.Fatal(e)
	}
}
func TestScene3DV2AndV1Compatibility(t *testing.T) {
	s, e := ParseScene3D(sceneBytes(t, sceneFixture(t, "v2")))
	if e != nil || s.Version != 2 || s.Cameras[0].ID != "hero" || s.States[1].Easing == nil || *s.States[1].Easing != "ease-in-out" || s.Objects[0].Material.Preset == nil || *s.Objects[0].Material.Preset != "glossy-plastic" || s.Environment.Preset != "studio-soft" {
		t.Fatal(s, e)
	}
	if _, e = ParseScene3D(sceneBytes(t, sceneFixture(t, "v1"))); e != nil {
		t.Fatal(e)
	}
	d := sceneFixture(t, "v1")
	d["cameras"] = []any{map[string]any{"id": "hero", "position": []any{1, 1, 1}}}
	if _, e = ParseScene3D(sceneBytes(t, d)); e != nil {
		t.Fatal(e)
	}
	sceneObject(d, 1)["material"].(map[string]any)["color"] = "token:color.violet"
	if _, e = ParseScene3D(sceneBytes(t, d)); e == nil || !strings.Contains(e.Error(), "version") {
		t.Fatal(e)
	}
}
func TestScene3DV2RejectsBadTokensURIsStatesRanges(t *testing.T) {
	mutations := []func(map[string]any){func(d map[string]any) { sceneObject(d, 0)["material"].(map[string]any)["color"] = "token:violet" }, func(d map[string]any) {
		sceneObject(d, 0)["material"].(map[string]any)["color"] = "token:color.brand.violet"
	}, func(d map[string]any) {
		sceneObject(d, 0)["material"].(map[string]any)["color"] = "token:color.vio let"
	}, func(d map[string]any) { d["brand"] = "https://example.com/brand.json" }, func(d map[string]any) { sceneObject(d, 2)["src"] = "../model.glb" }, func(d map[string]any) { sceneObject(d, 2)["attachment_id"] = "att1" }, func(d map[string]any) { delete(sceneObject(d, 2), "src") }, func(d map[string]any) { sceneObject(d, 0)["src"] = "otto://design/x1" }, func(d map[string]any) { sceneObject(d, 1)["radius"] = 0.1 }, func(d map[string]any) { sceneObject(d, 0)["radius"] = 0.9 }, func(d map[string]any) { sceneObject(d, 1)["material"].(map[string]any)["ior"] = 3.0 }, func(d map[string]any) { sceneObject(d, 0)["material"].(map[string]any)["clearcoat"] = 1.5 }, func(d map[string]any) { sceneObject(d, 0)["material"].(map[string]any)["preset"] = "chrome" }, func(d map[string]any) { sceneMap(d, "environment")["preset"] = "forest" }, func(d map[string]any) { sceneMap(d, "environment")["intensity"] = -1 }, func(d map[string]any) {
		d["cameras"] = []any{map[string]any{"id": "a", "position": []any{0, 0, 1}}, map[string]any{"id": "a", "position": []any{0, 0, 2}}}
	}, func(d map[string]any) { d["cameras"].([]any)[0].(map[string]any)["fov"] = 200 }, func(d map[string]any) {
		d["states"].([]any)[1].(map[string]any)["overrides"] = map[string]any{"ghost": map[string]any{"visible": false}}
	}, func(d map[string]any) { d["states"].([]any)[1].(map[string]any)["duration_ms"] = 60000 }, func(d map[string]any) { d["states"].([]any)[1].(map[string]any)["easing"] = "bounce" }, func(d map[string]any) { d["default_state"] = "hover" }, func(d map[string]any) { sceneMap(d, "turntable")["speed"] = 1000 }, func(d map[string]any) { d["states"].([]any)[0].(map[string]any)["id"] = "../x" }, func(d map[string]any) { d["version"] = 3 }}
	for i, mutate := range mutations {
		d := sceneFixture(t, "v2")
		mutate(d)
		if _, e := ParseScene3D(sceneBytes(t, d)); e == nil {
			t.Errorf("mutation%d accepted", i)
		}
	}
}
func TestScene3DHostValidatorAndValueBeforeTypedSemantics(t *testing.T) {
	for _, s := range []string{`{"type":false,"type":"otto-scene3d","version":1}`, `["otto-scene3d",1]`, `{"type":"otto-scene3d","version":1,"objects":[{"id":"x","type":{"box":null}}]}`} {
		if _, e := ParseScene3D([]byte(s)); e != nil {
			t.Error(s, e)
		}
	}
	for _, s := range []string{`{"type":"otto-scene3d","version":1.0}`, `{"type":"otto-scene3d","version":-0}`, `{"type":"otto-scene3d","version":1,"camera":{"position":[0,0]}}`, `{"type":"otto-scene3d","version":1,"camera":{"position":[0,0,0,0]}}`, `{"type":"otto-scene3d","version":1,"objects":null}`, `{"type":"otto-scene3d","version":1,"future":"\ud800"}`} {
		if _, e := ParseScene3D([]byte(s)); e == nil {
			t.Error("accepted", s)
		}
	}
	if e := ValidateHostContent("scene3d", []byte(`{"type":"otto-scene3d","version":1,"objects":[]}`)); e != nil {
		t.Fatal(e)
	}
	if ValidateHostContent("scene3d", []byte(`{"type":"nope","version":1}`)) == nil || ValidateHostContent("scene3d", []byte("not json")) == nil {
		t.Fatal("missing host validation")
	}
	if e := ValidateHostContent("html", []byte("<p>x</p>")); e != nil {
		t.Fatal(e)
	}
}

func TestScene3DFixedTupleSourceDiagnosticsAndDefaults(t *testing.T) {
	for _, c := range [][2]string{{`{"type":"otto-scene3d","version":1,"camera":{"position":false}}`, "expected an array of length 3"}, {`{"type":"otto-scene3d","version":1,"camera":{"position":[1,2]}}`, "invalid length 2, expected an array of length 3"}, {`{"type":"otto-scene3d","version":1,"camera":{"position":[1,2,3,false]}}`, "invalid length 4, expected fewer elements in array"}, {`{"type":"otto-scene3d","version":1,"objects":[{"id":"x","type":"box","position":[0,1e300,0]}]}`, "within -1000000..=1000000"}} {
		_, e := ParseScene3D([]byte(c[0]))
		if e == nil || !strings.Contains(e.Error(), c[1]) {
			t.Error(c, e)
		}
	}
	s, e := ParseScene3D([]byte(`{"type":"otto-scene3d","version":1,"objects":[{"id":"x","type":"box"}]}`))
	if e != nil || s.Objects[0].Scale != [3]float64{1, 1, 1} || s.Objects[0].Position != [3]float64{} || s.Lights == nil || s.Groups == nil {
		t.Fatal(s, e)
	}
}
