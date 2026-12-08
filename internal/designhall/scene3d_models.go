package designhall

type Scene3D struct {
	DocType      string              `json:"type"`
	Version      uint32              `json:"version"`
	Background   *string             `json:"background"`
	Grid         *bool               `json:"grid"`
	Camera       *SceneCamera        `json:"camera"`
	Lights       []SceneLight        `json:"lights"`
	Objects      []SceneObject3d     `json:"objects"`
	Groups       []SceneGroup        `json:"groups"`
	Brand        *string             `json:"brand"`
	Environment  *SceneEnvironment   `json:"environment"`
	Cameras      []SceneCameraPreset `json:"cameras"`
	States       []SceneState        `json:"states"`
	DefaultState *string             `json:"default_state"`
	Turntable    *SceneTurntable     `json:"turntable"`
}

type SceneEnvironment struct {
	Preset     string   `json:"preset"`
	Intensity  *float64 `json:"intensity"`
	Background *bool    `json:"background"`
	Rotation   *float64 `json:"rotation"`
}

type SceneCameraPreset struct {
	ID       string     `json:"id"`
	Name     *string    `json:"name"`
	Position [3]float64 `json:"position"`
	Target   [3]float64 `json:"target"`
	Fov      *float64   `json:"fov"`
}

type SceneState struct {
	ID         string                        `json:"id"`
	Name       *string                       `json:"name"`
	DurationMS *uint32                       `json:"duration_ms"`
	Easing     *string                       `json:"easing"`
	Overrides  map[string]SceneStateOverride `json:"overrides"`
}

type SceneStateOverride struct {
	Position *[3]float64 `json:"position"`
	Rotation *[3]float64 `json:"rotation"`
	Scale    *[3]float64 `json:"scale"`
	Visible  *bool       `json:"visible"`
	Opacity  *float64    `json:"opacity"`
	Color    *string     `json:"color"`
	Emissive *string     `json:"emissive"`
}

type SceneTurntable struct {
	Enabled *bool    `json:"enabled"`
	Speed   *float64 `json:"speed"`
}

type SceneCamera struct {
	Position [3]float64 `json:"position"`
	Target   [3]float64 `json:"target"`
	Fov      *float64   `json:"fov"`
}

type SceneLight struct {
	ID        string      `json:"id"`
	Kind      string      `json:"type"`
	Position  *[3]float64 `json:"position"`
	Target    *[3]float64 `json:"target"`
	Intensity *float64    `json:"intensity"`
	Color     *string     `json:"color"`
	Shadow    *bool       `json:"shadow"`
}

type SceneObject3d struct {
	ID           string         `json:"id"`
	Name         *string        `json:"name"`
	Kind         string         `json:"type"`
	Position     [3]float64     `json:"position"`
	Rotation     [3]float64     `json:"rotation"`
	Scale        [3]float64     `json:"scale"`
	Material     *SceneMaterial `json:"material"`
	AttachmentID *string        `json:"attachment_id"`
	Text         *string        `json:"text"`
	Visible      *bool          `json:"visible"`
	Notes        *string        `json:"notes"`
	Src          *string        `json:"src"`
	Radius       *float64       `json:"radius"`
}

type SceneMaterial struct {
	Color              *string  `json:"color"`
	Metalness          *float64 `json:"metalness"`
	Roughness          *float64 `json:"roughness"`
	Opacity            *float64 `json:"opacity"`
	Emissive           *string  `json:"emissive"`
	Wireframe          *bool    `json:"wireframe"`
	Preset             *string  `json:"preset"`
	Clearcoat          *float64 `json:"clearcoat"`
	ClearcoatRoughness *float64 `json:"clearcoat_roughness"`
	Transmission       *float64 `json:"transmission"`
	Ior                *float64 `json:"ior"`
	Thickness          *float64 `json:"thickness"`
	Sheen              *float64 `json:"sheen"`
	EmissiveIntensity  *float64 `json:"emissive_intensity"`
}

type SceneGroup struct {
	ID       string   `json:"id"`
	Name     *string  `json:"name"`
	Children []string `json:"children"`
}
