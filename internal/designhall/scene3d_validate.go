package designhall

import (
	"fmt"
	"math"
	"otto/internal/rustdebug"
	"sort"
	"strconv"
	"strings"
)

func sceneSafeComponent(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\\x00")
}
func sceneID(at, id string, seen map[string]bool) error {
	if !sceneSafeComponent(id) || len(id) > 128 {
		return sceneBad(at + ".id " + rustdebug.Quote(id) + " is not a safe id")
	}
	if seen[id] {
		return sceneBad(at + ".id " + rustdebug.Quote(id) + " is duplicated")
	}
	seen[id] = true
	return nil
}
func sceneString(at string, s *string, max int) error {
	if s != nil && chars(*s) > max {
		return sceneBad(fmt.Sprintf("%s exceeds %d characters", at, max))
	}
	return nil
}
func sceneNumber(at string, n, lo, hi float64) error {
	if math.IsNaN(n) || math.IsInf(n, 0) || n < lo || n > hi {
		return sceneBad(fmt.Sprintf("%s must be a finite number within %s..=%s", at, rustFloatDisplay(lo), rustFloatDisplay(hi)))
	}
	return nil
}
func rustFloatDisplay(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }
func sceneVector(at string, v [3]float64) error {
	for i, x := range v {
		if e := sceneNumber(fmt.Sprintf("%s[%d]", at, i), x, -1e6, 1e6); e != nil {
			return e
		}
	}
	return nil
}
func sceneColor(at, c string) error {
	h, ok := strings.CutPrefix(c, "#")
	valid := ok && (len(h) == 3 || len(h) == 6)
	for i := range h {
		b := h[i]
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F') {
			valid = false
		}
	}
	if !valid {
		return sceneBad(at + " must be a #rgb / #rrggbb colour, got " + rustdebug.Quote(c))
	}
	return nil
}
func sceneColorToken(at, c string, v2 bool) error {
	rest, ok := strings.CutPrefix(c, "token:")
	if !ok {
		return sceneColor(at, c)
	}
	if !v2 {
		return sceneBad(at + ": token colours (" + rustdebug.Quote(c) + ") need \"version\": 2")
	}
	name, found := strings.CutPrefix(rest, "color.")
	if !found {
		name = ""
	}
	if !ValidTokenName(name) {
		return sceneBad(at + " must be a #rrggbb colour or token:color.<name>, got " + rustdebug.Quote(c))
	}
	return nil
}
func sceneURI(at, s string) error {
	if ParseDesignURI(s) == nil {
		return sceneBad(at + " must be an otto://design/<id>[@approved|@latest|@vN] reference, got " + rustdebug.Quote(s))
	}
	return nil
}
func validateScene(s Scene3D) error {
	if s.DocType != "otto-scene3d" {
		return sceneBad("type must be \"otto-scene3d\", got " + rustdebug.Quote(s.DocType))
	}
	if s.Version != 1 && s.Version != 2 {
		return sceneBad(fmt.Sprintf("unsupported version %d (expected 1 or 2)", s.Version))
	}
	v2 := s.Version >= 2
	if s.Background != nil {
		if e := sceneColor("background", *s.Background); e != nil {
			return e
		}
	}
	if s.Camera != nil {
		if e := checkSceneCamera("camera", s.Camera.Position, s.Camera.Target, s.Camera.Fov); e != nil {
			return e
		}
	}
	if len(s.Lights) > 64 {
		return sceneBad(fmt.Sprintf("too many lights (%d > 64)", len(s.Lights)))
	}
	if len(s.Objects) > 2000 {
		return sceneBad(fmt.Sprintf("too many objects (%d > 2000)", len(s.Objects)))
	}
	if len(s.Groups) > 500 {
		return sceneBad(fmt.Sprintf("too many groups (%d > 500)", len(s.Groups)))
	}
	ids := map[string]bool{}
	for i, l := range s.Lights {
		at := fmt.Sprintf("lights[%d]", i)
		if e := sceneID(at, l.ID, ids); e != nil {
			return e
		}
		for _, v := range []struct {
			key   string
			value *[3]float64
		}{{"position", l.Position}, {"target", l.Target}} {
			if v.value != nil {
				if e := sceneVector(at+"."+v.key, *v.value); e != nil {
					return e
				}
			}
		}
		if l.Intensity != nil {
			if e := sceneNumber(at+".intensity", *l.Intensity, 0, 1e6); e != nil {
				return e
			}
		}
		if l.Color != nil {
			if e := sceneColor(at+".color", *l.Color); e != nil {
				return e
			}
		}
	}
	for i, o := range s.Objects {
		at := fmt.Sprintf("objects[%d]", i)
		if e := sceneID(at, o.ID, ids); e != nil {
			return e
		}
		if e := sceneString(at+".name", o.Name, 200); e != nil {
			return e
		}
		for _, v := range []struct {
			key   string
			value [3]float64
		}{{"position", o.Position}, {"rotation", o.Rotation}, {"scale", o.Scale}} {
			if e := sceneVector(at+"."+v.key, v.value); e != nil {
				return e
			}
		}
		if o.Material != nil {
			if e := sceneMaterial(at+".material", *o.Material, v2); e != nil {
				return e
			}
		}
		if o.Kind == "gltf" {
			switch {
			case o.AttachmentID != nil && o.Src != nil:
				return sceneBad(at + ": gltf objects take attachment_id OR src, not both")
			case o.AttachmentID != nil:
				if !sceneSafeComponent(*o.AttachmentID) {
					return sceneBad(at + ".attachment_id " + rustdebug.Quote(*o.AttachmentID) + " is not a safe id")
				}
			case o.Src != nil:
				if e := sceneURI(at+".src", *o.Src); e != nil {
					return e
				}
			default:
				return sceneBad(at + ": gltf objects require attachment_id (or a v2 src)")
			}
		} else {
			if o.AttachmentID != nil {
				return sceneBad(at + ".attachment_id is only valid on gltf objects")
			}
			if o.Src != nil {
				return sceneBad(at + ".src is only valid on gltf objects")
			}
		}
		if o.Radius != nil {
			if o.Kind != "box" {
				return sceneBad(at + ".radius is only valid on box objects")
			}
			if e := sceneNumber(at+".radius", *o.Radius, 0, 0.5); e != nil {
				return e
			}
		}
		if e := sceneString(at+".text", o.Text, 2000); e != nil {
			return e
		}
		if e := sceneString(at+".notes", o.Notes, 4000); e != nil {
			return e
		}
	}
	for i, g := range s.Groups {
		at := fmt.Sprintf("groups[%d]", i)
		if e := sceneID(at, g.ID, ids); e != nil {
			return e
		}
		if e := sceneString(at+".name", g.Name, 200); e != nil {
			return e
		}
		if len(g.Children) > 2000 {
			return sceneBad(at + ".children is too long")
		}
	}
	objects, groups := map[string]bool{}, map[string]bool{}
	for _, o := range s.Objects {
		objects[o.ID] = true
	}
	for _, g := range s.Groups {
		groups[g.ID] = true
	}
	for i, g := range s.Groups {
		for _, c := range g.Children {
			if c == g.ID {
				return sceneBad(fmt.Sprintf("groups[%d] contains itself", i))
			}
			if !objects[c] && !groups[c] {
				return sceneBad(fmt.Sprintf("groups[%d] references unknown id %s", i, rustdebug.Quote(c)))
			}
		}
	}
	return validateSceneV2(s, objects, v2)
}
func checkSceneCamera(at string, position, target [3]float64, fov *float64) error {
	if e := sceneVector(at+".position", position); e != nil {
		return e
	}
	if e := sceneVector(at+".target", target); e != nil {
		return e
	}
	if fov != nil && (math.IsNaN(*fov) || math.IsInf(*fov, 0) || *fov < 1 || *fov > 179) {
		return sceneBad(at + ".fov must be within 1..=179")
	}
	return nil
}
func sceneMaterial(at string, m SceneMaterial, v2 bool) error {
	if m.Color != nil {
		if e := sceneColorToken(at+".color", *m.Color, v2); e != nil {
			return e
		}
	}
	if m.Emissive != nil {
		if e := sceneColorToken(at+".emissive", *m.Emissive, v2); e != nil {
			return e
		}
	}
	for _, v := range []struct {
		k      string
		p      *float64
		lo, hi float64
	}{{"metalness", m.Metalness, 0, 1}, {"roughness", m.Roughness, 0, 1}, {"opacity", m.Opacity, 0, 1}, {"clearcoat", m.Clearcoat, 0, 1}, {"clearcoat_roughness", m.ClearcoatRoughness, 0, 1}, {"transmission", m.Transmission, 0, 1}, {"sheen", m.Sheen, 0, 1}, {"ior", m.Ior, 1, 2.333}, {"thickness", m.Thickness, 0, 10}, {"emissive_intensity", m.EmissiveIntensity, 0, 100}} {
		if v.p != nil {
			if e := sceneNumber(at+"."+v.k, *v.p, v.lo, v.hi); e != nil {
				return e
			}
		}
	}
	return nil
}
func validateSceneV2(s Scene3D, objectIDs map[string]bool, v2 bool) error {
	if s.Brand != nil {
		if e := sceneURI("brand", *s.Brand); e != nil {
			return e
		}
	}
	if s.Environment != nil {
		if s.Environment.Intensity != nil {
			if e := sceneNumber("environment.intensity", *s.Environment.Intensity, 0, 10); e != nil {
				return e
			}
		}
		if s.Environment.Rotation != nil {
			if e := sceneNumber("environment.rotation", *s.Environment.Rotation, -360, 360); e != nil {
				return e
			}
		}
	}
	if s.Turntable != nil && s.Turntable.Speed != nil {
		if e := sceneNumber("turntable.speed", *s.Turntable.Speed, -360, 360); e != nil {
			return e
		}
	}
	if len(s.Cameras) > 32 {
		return sceneBad(fmt.Sprintf("too many cameras (%d > 32)", len(s.Cameras)))
	}
	cameraIDs := map[string]bool{}
	for i, c := range s.Cameras {
		at := fmt.Sprintf("cameras[%d]", i)
		if e := sceneID(at, c.ID, cameraIDs); e != nil {
			return e
		}
		if e := sceneString(at+".name", c.Name, 200); e != nil {
			return e
		}
		if e := checkSceneCamera(at, c.Position, c.Target, c.Fov); e != nil {
			return e
		}
	}
	if len(s.States) > 32 {
		return sceneBad(fmt.Sprintf("too many states (%d > 32)", len(s.States)))
	}
	stateIDs := map[string]bool{}
	for i, st := range s.States {
		at := fmt.Sprintf("states[%d]", i)
		if e := sceneID(at, st.ID, stateIDs); e != nil {
			return e
		}
		if e := sceneString(at+".name", st.Name, 200); e != nil {
			return e
		}
		if st.DurationMS != nil && *st.DurationMS > 10000 {
			return sceneBad(at + ".duration_ms must be ≤ 10000")
		}
		if len(st.Overrides) > 2000 {
			return sceneBad(at + ".overrides is too long")
		}
		keys := []string{}
		for id := range st.Overrides {
			keys = append(keys, id)
		}
		sort.Strings(keys)
		for _, id := range keys {
			ov := st.Overrides[id]
			oat := at + ".overrides[" + rustdebug.Quote(id) + "]"
			if !objectIDs[id] {
				return sceneBad(oat + " references unknown object")
			}
			for _, v := range []struct {
				k string
				p *[3]float64
			}{{"position", ov.Position}, {"rotation", ov.Rotation}, {"scale", ov.Scale}} {
				if v.p != nil {
					if e := sceneVector(oat+"."+v.k, *v.p); e != nil {
						return e
					}
				}
			}
			if ov.Opacity != nil {
				if e := sceneNumber(oat+".opacity", *ov.Opacity, 0, 1); e != nil {
					return e
				}
			}
			if ov.Color != nil {
				if e := sceneColorToken(oat+".color", *ov.Color, v2); e != nil {
					return e
				}
			}
			if ov.Emissive != nil {
				if e := sceneColorToken(oat+".emissive", *ov.Emissive, v2); e != nil {
					return e
				}
			}
		}
	}
	if s.DefaultState != nil && !stateIDs[*s.DefaultState] {
		return sceneBad("default_state " + rustdebug.Quote(*s.DefaultState) + " is not a state id")
	}
	return nil
}
