package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
)

type exactPopoutRecorder struct{ route string }

func (r *exactPopoutRecorder) OpenPopout(_ context.Context, a PopoutArgs) (string, error) {
	r.route = a.Route
	return "w1", nil
}
func (r *exactPopoutRecorder) OpenInOtto(_ context.Context, a OpenInOttoArgs) error {
	if a.Route != nil {
		r.route = *a.Route
	}
	return nil
}

type exactRoomRecorder struct{ credential RoomCredential }

func (r *exactRoomRecorder) OpenRoomWindow(context.Context, Caller, string) (string, error) {
	return "room", nil
}
func (r *exactRoomRecorder) OpenHostRoomWindow(_ context.Context, _ Caller, a HostRoomArgs) (string, error) {
	r.credential = a.Credential
	return "host-room-1", nil
}
func (r *exactRoomRecorder) GetHostRoomContext(context.Context, Caller) (HostRoomContext, error) {
	return HostRoomContext{}, nil
}
func TestIndependentNativeArgumentsIgnoreCaseAliasesWithoutOverridingCanonical(t *testing.T) {
	popout, rooms := &exactPopoutRecorder{}, &exactRoomRecorder{}
	transport, frame := localFixture(t, Services{Popout: popout, Rooms: rooms})
	_, e := transport.Dispatch(context.Background(), frame, Request{Command: "open_popout", Args: json.RawMessage(`{"route":"agents","Route":"settings"}`)})
	if e != nil || popout.route != "agents" {
		t.Error("source Tauri exact route lookup overridden", popout.route, e)
	}
	_, e = transport.Dispatch(context.Background(), frame, Request{Command: "open_host_room_window", Args: json.RawMessage(`{"origin":"https://rooms.invalid","credential":{"room_id":"r","member_id":"m","token":"source-token","Token":"other-token"}}`)})
	if e != nil || rooms.credential.Token != "source-token" {
		t.Error("source nested RoomCredential token overridden", rooms.credential, e)
	}
	var args OpenInOttoArgs
	if e = decodeRequired(json.RawMessage(`{"Route":"settings"}`), &args); e != nil || args.Route != nil {
		t.Error("unknown casing must not populate optional route", args, e)
	}
}
func TestIndependentNativeArgumentsPreserveOpaquePayloadAndNestedRules(t *testing.T) {
	raw := json.RawMessage(`{"message":{"route":"agents","Route":"opaque-value","nested":{"token":"a","Token":"b"}},"Message":{"replacement":true},"source-compatible-extra":true}`)
	var a MessageArgs
	if e := decodeRequired(raw, &a, "message"); e != nil {
		t.Fatal(e)
	}
	if string(a.Message) != `{"route":"agents","Route":"opaque-value","nested":{"token":"a","Token":"b"}}` {
		t.Fatal("opaque message fields changed", string(a.Message))
	}
	if e := decodeRequired(json.RawMessage(`{"message":null}`), &a, "message"); e != nil || string(a.Message) != "null" {
		t.Fatal("source Value null rejected", string(a.Message), e)
	}
	var p PaneOpenArgs
	for _, raw := range []string{`{"Route":"agents","bounds":{"x":0,"y":0,"width":1,"height":1}}`, `{"route":null,"bounds":{"x":0,"y":0,"width":1,"height":1}}`, `{"route":"agents","bounds":{"x":0,"y":0,"width":1,"height":1,"X":2}}`} {
		if e := decodeRequired(json.RawMessage(raw), &p, "route", "bounds"); !errors.Is(e, ErrArguments) {
			t.Fatal("source missing/null/Bounds denyunknown changed", raw, e)
		}
	}
	if e := decodeRequired(json.RawMessage(`{"route":1}`), &p, "route", "bounds"); e == nil || !strings.Contains(e.Error(), "missing field bounds") {
		t.Fatal("required-field rejection precedence changed", e)
	}
	var credential RoomCredential
	if e := json.Unmarshal([]byte(`{"room_id":"r","member_id":"m","token":"t","Token":false,"unknown":{"x":1}}`), &credential); e != nil || credential.Token != "t" {
		t.Fatal("nested serde ignores unknowncase/unknown extras", credential, e)
	}
}

type nativeArgVector struct {
	value any
	raw   string
}

func TestIndependentAllFortySixCommandArgumentVectors(t *testing.T) {
	v := map[string]nativeArgVector{
		"NoArgs": {NoArgs{}, `{}`}, "PaneOpenArgs": {PaneOpenArgs{}, `{"route":"agents","bounds":{"x":0,"y":1,"width":320,"height":240}}`}, "PaneLayoutArgs": {PaneLayoutArgs{}, `{"bounds":{"x":0,"y":1,"width":320,"height":240},"visible":true}`}, "MessageArgs": {MessageArgs{}, `{"message":{"route":"agents","Route":"opaque","map":{"token":"a","Token":"b"}}}`}, "PaneModeArgs": {PaneModeArgs{}, `{"pane":"side"}`}, "PaneActionArgs": {PaneActionArgs{}, `{"action":"maximize","monitor":42}`}, "BadgeArgs": {BadgeArgs{}, `{"count":4}`}, "BrowserOpenArgs": {BrowserOpenArgs{}, `{"id":"tab1","url":"https://example.invalid","x":0,"y":1,"width":320,"height":240}`}, "BrowserBoundsArgs": {BrowserBoundsArgs{}, `{"id":"tab1","x":0,"y":1,"width":320,"height":240}`}, "BrowserNavigateArgs": {BrowserNavigateArgs{}, `{"id":"tab1","url":"https://example.invalid"}`}, "BrowserEvalArgs": {BrowserEvalArgs{}, `{"id":"tab1","js":"1+1"}`}, "IDArgs": {IDArgs{}, `{"id":"source-id"}`}, "AccelArgs": {AccelArgs{}, `{"accel":"Cmd+K"}`}, "SnipArgs": {SnipArgs{}, `{"snipId":"snip1"}`}, "ShortcutSetArgs": {ShortcutSetArgs{}, `{"id":"shortcut1","accel":"Cmd+K"}`}, "BarResizeArgs": {BarResizeArgs{}, `{"height":80,"width":400,"radius":12}`}, "TrayStatusArgs": {TrayStatusArgs{}, `{"running":1,"needsYou":2}`}, "PopoutArgs": {PopoutArgs{}, `{"route":"agents","title":"Source"}`}, "OpenInOttoArgs": {OpenInOttoArgs{}, `{"route":"agents"}`}, "RoomArgs": {RoomArgs{}, `{"url":"https://rooms.invalid/r"}`}, "HostRoomArgs": {HostRoomArgs{}, `{"origin":"https://rooms.invalid","credential":{"room_id":"r","member_id":"m","token":"t"}}`}}
	if len(Commands()) != 46 {
		t.Fatal("source46-command inventory changed", len(Commands()))
	}
	checked := 0
	for _, command := range Commands() {
		t.Run(command.Name, func(t *testing.T) {
			vector, ok := v[command.Arguments]
			if !ok {
				t.Fatal("missing source argument vector", command.Arguments)
			}
			newTarget := func() any { return reflect.New(reflect.TypeOf(vector.value)).Interface() }
			baseline := newTarget()
			if e := decodeRequired(json.RawMessage(vector.raw), baseline, command.required...); e != nil {
				t.Fatal("canonical source argument vector rejected", e)
			}
			var fields map[string]json.RawMessage
			if e := json.Unmarshal([]byte(vector.raw), &fields); e != nil {
				t.Fatal(e)
			}
			keys := make([]string, 0, len(fields))
			for k := range fields {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, key := range keys {
				fields[strings.ToUpper(key[:1])+key[1:]] = json.RawMessage(`{"source-unknown-case":true}`)
			}
			fields["source-compatible-extra"] = json.RawMessage(`{"opaque":true}`)
			augmented, _ := json.Marshal(fields)
			actual := newTarget()
			if e := decodeRequired(augmented, actual, command.required...); e != nil {
				t.Error("source-valid unknowncase/extra args rejected", e)
			} else if !reflect.DeepEqual(actual, baseline) {
				t.Error("source-unknown casing overwrote canonical args", actual, baseline)
			}
			if len(command.required) > 0 {
				missing := command.required[0]
				delete(fields, missing)
				candidate, _ := json.Marshal(fields)
				if e := decodeRequired(candidate, newTarget(), command.required...); e == nil || !strings.Contains(e.Error(), "missing field "+missing) {
					t.Error("case alias satisfied required source key", missing, e)
				}
			}
			checked++
		})
	}
	if checked != 46 {
		t.Fatal("not all46 source command vectors checked", checked)
	}
}
