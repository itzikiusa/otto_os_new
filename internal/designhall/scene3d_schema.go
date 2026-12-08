package designhall

import (
	"otto/internal/serdejson"
)

func sceneSchema() serdejson.Schema {
	fixedThree := 3
	sGroup := serdejson.Schema{Name: "Group", Fields: []serdejson.Field{
		{Name: "id", Required: true, Kind: serdejson.String},
		{Name: "name", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "children", Default: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}},
	}}
	sMaterial := serdejson.Schema{Name: "Material", Fields: []serdejson.Field{
		{Name: "color", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "metalness", Default: true, Nullable: true, Kind: serdejson.Float64},
		{Name: "roughness", Default: true, Nullable: true, Kind: serdejson.Float64},
		{Name: "opacity", Default: true, Nullable: true, Kind: serdejson.Float64},
		{Name: "emissive", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "wireframe", Default: true, Nullable: true, Kind: serdejson.Bool},
		{Name: "preset", Default: true, Nullable: true, Kind: serdejson.Enum, Variants: []string{"glossy-plastic", "brushed-metal", "frosted-glass", "matte-paper", "satin"}},
		{Name: "clearcoat", Default: true, Nullable: true, Kind: serdejson.Float64},
		{Name: "clearcoat_roughness", Default: true, Nullable: true, Kind: serdejson.Float64},
		{Name: "transmission", Default: true, Nullable: true, Kind: serdejson.Float64},
		{Name: "ior", Default: true, Nullable: true, Kind: serdejson.Float64},
		{Name: "thickness", Default: true, Nullable: true, Kind: serdejson.Float64},
		{Name: "sheen", Default: true, Nullable: true, Kind: serdejson.Float64},
		{Name: "emissive_intensity", Default: true, Nullable: true, Kind: serdejson.Float64},
	}}
	sObject3d := serdejson.Schema{Name: "Object3d", Fields: []serdejson.Field{
		{Name: "id", Required: true, Kind: serdejson.String},
		{Name: "name", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "type", Required: true, Kind: serdejson.Enum, Variants: []string{"box", "sphere", "cylinder", "cone", "torus", "plane", "text", "gltf", "group"}},
		{Name: "position", Default: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Float64}, FixedLength: &fixedThree},
		{Name: "rotation", Default: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Float64}, FixedLength: &fixedThree},
		{Name: "scale", Default: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Float64}, FixedLength: &fixedThree},
		{Name: "material", Default: true, Nullable: true, Kind: serdejson.Struct, Schema: &sMaterial},
		{Name: "attachment_id", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "text", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "visible", Default: true, Nullable: true, Kind: serdejson.Bool},
		{Name: "notes", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "src", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "radius", Default: true, Nullable: true, Kind: serdejson.Float64},
	}}
	sLight := serdejson.Schema{Name: "Light", Fields: []serdejson.Field{
		{Name: "id", Required: true, Kind: serdejson.String},
		{Name: "type", Required: true, Kind: serdejson.Enum, Variants: []string{"directional", "ambient", "point", "spot", "hemisphere"}},
		{Name: "position", Default: true, Nullable: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Float64}, FixedLength: &fixedThree},
		{Name: "target", Default: true, Nullable: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Float64}, FixedLength: &fixedThree},
		{Name: "intensity", Default: true, Nullable: true, Kind: serdejson.Float64},
		{Name: "color", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "shadow", Default: true, Nullable: true, Kind: serdejson.Bool},
	}}
	sCamera := serdejson.Schema{Name: "Camera", Fields: []serdejson.Field{
		{Name: "position", Required: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Float64}, FixedLength: &fixedThree},
		{Name: "target", Default: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Float64}, FixedLength: &fixedThree},
		{Name: "fov", Default: true, Nullable: true, Kind: serdejson.Float64},
	}}
	sTurntable := serdejson.Schema{Name: "Turntable", Fields: []serdejson.Field{
		{Name: "enabled", Default: true, Nullable: true, Kind: serdejson.Bool},
		{Name: "speed", Default: true, Nullable: true, Kind: serdejson.Float64},
	}}
	sStateOverride := serdejson.Schema{Name: "StateOverride", Fields: []serdejson.Field{
		{Name: "position", Default: true, Nullable: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Float64}, FixedLength: &fixedThree},
		{Name: "rotation", Default: true, Nullable: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Float64}, FixedLength: &fixedThree},
		{Name: "scale", Default: true, Nullable: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Float64}, FixedLength: &fixedThree},
		{Name: "visible", Default: true, Nullable: true, Kind: serdejson.Bool},
		{Name: "opacity", Default: true, Nullable: true, Kind: serdejson.Float64},
		{Name: "color", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "emissive", Default: true, Nullable: true, Kind: serdejson.String},
	}}
	sState := serdejson.Schema{Name: "State", Fields: []serdejson.Field{
		{Name: "id", Required: true, Kind: serdejson.String},
		{Name: "name", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "duration_ms", Default: true, Nullable: true, Kind: serdejson.Uint32},
		{Name: "easing", Default: true, Nullable: true, Kind: serdejson.Enum, Variants: []string{"linear", "ease-in", "ease-out", "ease-in-out", "spring"}},
		{Name: "overrides", Default: true, Kind: serdejson.Map, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &sStateOverride}},
	}}
	sCameraPreset := serdejson.Schema{Name: "CameraPreset", Fields: []serdejson.Field{
		{Name: "id", Required: true, Kind: serdejson.String},
		{Name: "name", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "position", Required: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Float64}, FixedLength: &fixedThree},
		{Name: "target", Default: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Float64}, FixedLength: &fixedThree},
		{Name: "fov", Default: true, Nullable: true, Kind: serdejson.Float64},
	}}
	sEnvironment := serdejson.Schema{Name: "Environment", Fields: []serdejson.Field{
		{Name: "preset", Required: true, Kind: serdejson.Enum, Variants: []string{"studio-soft", "sunset", "night", "none"}},
		{Name: "intensity", Default: true, Nullable: true, Kind: serdejson.Float64},
		{Name: "background", Default: true, Nullable: true, Kind: serdejson.Bool},
		{Name: "rotation", Default: true, Nullable: true, Kind: serdejson.Float64},
	}}
	sScene3d := serdejson.Schema{Name: "Scene3d", Fields: []serdejson.Field{
		{Name: "type", Required: true, Kind: serdejson.String},
		{Name: "version", Required: true, Kind: serdejson.Uint32},
		{Name: "background", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "grid", Default: true, Nullable: true, Kind: serdejson.Bool},
		{Name: "camera", Default: true, Nullable: true, Kind: serdejson.Struct, Schema: &sCamera},
		{Name: "lights", Default: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &sLight}},
		{Name: "objects", Default: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &sObject3d}},
		{Name: "groups", Default: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &sGroup}},
		{Name: "brand", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "environment", Default: true, Nullable: true, Kind: serdejson.Struct, Schema: &sEnvironment},
		{Name: "cameras", Default: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &sCameraPreset}},
		{Name: "states", Default: true, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &sState}},
		{Name: "default_state", Default: true, Nullable: true, Kind: serdejson.String},
		{Name: "turntable", Default: true, Nullable: true, Kind: serdejson.Struct, Schema: &sTurntable},
	}}
	return sScene3d
}
