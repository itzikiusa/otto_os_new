package windows

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/nativebridge"
	"testing"
)

func TestRoleSpecsSeparateRemoteRoomAndLocalNativeCapabilities(t *testing.T) {
	cases := []struct {
		role                             ViewRole
		label, url                       string
		local, bridge, persistent, panel bool
	}{
		{RolePopout, "popout-1", "wails://wails/index.html?popout=1#/home", true, true, true, false},
		{RoleHostedRoom, "host-room-1", "wails://wails/index.html#/room-host/room_1", true, true, true, false},
		{RoleInvitation, "room-1", "https://rooms.example/#/room/room_1/0123456789abcdef", false, false, false, false},
		{RoleTray, "otto-tray", "wails://wails/index.html#/tray", true, true, true, true},
		{RoleBar, "otto-bar", "wails://wails/index.html#/bar", true, true, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			spec, err := NewViewSpec(tc.role, tc.label, tc.url, "Otto")
			if err != nil {
				t.Fatal(err)
			}
			if spec.Role.LocalAssets() != tc.local || spec.Role.NativeBridge() != tc.bridge || spec.Role.PersistentStorage() != tc.persistent || spec.Role.Panel() != tc.panel {
				t.Fatalf("wrong native capabilities for %s: %+v", tc.label, spec)
			}
		})
	}
}
func TestRoleSpecRejectsIdentityAndOriginConfusionBeforeNativeEffects(t *testing.T) {
	for _, tc := range []struct {
		role       ViewRole
		label, url string
	}{
		{RoleInvitation, "main", "https://rooms.example/"},
		{RoleInvitation, "room-1", "wails://wails/index.html"},
		{RolePopout, "room-1", "wails://wails/index.html"},
		{RolePopout, "popout-1", "https://rooms.example/"},
		{RoleHostedRoom, "host-room-1", "wails://wails/index.html#/settings"},
		{RoleTray, "otto-bar", "wails://wails/index.html#/tray"},
		{RoleTray, "otto-tray", "wails://other/index.html#/tray"},
		{ViewRole("unknown"), "unknown", "wails://wails/index.html"},
	} {
		if _, err := NewViewSpec(tc.role, tc.label, tc.url, "Otto"); err == nil {
			t.Fatalf("accepted mismatched native role %+v", tc)
		}
	}
}

type rolePlatform struct {
	calls     int
	operation string
	args      any
	failure   error
}

func (p *rolePlatform) bind(_ nativebridge.NativeView) error { return nil }

// This fake observes only the typed Go boundary; native object/isolation proof
// remains the coordinator's actual AppKit fixture, never this adapter.
func (p *rolePlatform) execute(_ context.Context, op string, args any) (json.RawMessage, error) {
	p.calls++
	p.operation = op
	p.args = args
	return json.RawMessage("null"), p.failure
}
func (p *rolePlatform) close(context.Context) error { return nil }
func TestCreateViewPropagatesNativeFailureAndRejectsMutatedSpec(t *testing.T) {
	spec, err := NewViewSpec(RolePopout, "popout-1", "wails://wails/index.html?popout=1#/home", "Home")
	if err != nil {
		t.Fatal(err)
	}
	platform := &rolePlatform{failure: errors.New("AppKit creation failed")}
	factory := &Factory{platform: platform}
	if err = factory.CreateView(context.Background(), spec); !errors.Is(err, platform.failure) {
		t.Fatalf("native failure lost: %v", err)
	}
	if platform.calls != 1 || platform.operation != "create-view" {
		t.Fatalf("wrong native operation: %+v", platform)
	}
	spec.Label = "room-1"
	if err = factory.CreateView(context.Background(), spec); err == nil {
		t.Fatal("mutated identity accepted")
	}
	if platform.calls != 1 {
		t.Fatal("invalid spec reached native effects")
	}
}

func TestPopoutFactoryEffectsPreserveNativeFailureAndRouteData(t *testing.T) {
	failure := errors.New("native effect failed")
	platform := &rolePlatform{failure: failure}
	factory := &Factory{platform: platform}
	if err := factory.Hide(context.Background(), "otto-tray"); !errors.Is(err, failure) {
		t.Fatalf("hide native failure %v", err)
	}
	if platform.operation != "hide-window" || platform.args.(map[string]string)["label"] != "otto-tray" {
		t.Fatalf("hide target %+v", platform)
	}
	if err := factory.SetRoute(context.Background(), "w2", "settings/appearance?tab=fonts"); !errors.Is(err, failure) {
		t.Fatalf("route native failure %v", err)
	}
	args := platform.args.(map[string]string)
	if platform.operation != "set-route" || args["label"] != "w2" || args["route"] != "settings/appearance?tab=fonts" {
		t.Fatalf("route target/data %+v", platform)
	}
}
