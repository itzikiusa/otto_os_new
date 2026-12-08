package games

import (
	"encoding/json"
	"os"
	"otto/internal/orderedjson"
	"testing"
)

func TestGameEventSerializationUsesSourceTaggedVariants(t *testing.T) {
	empty := View{ID: "id", Config: Config{Shooter, "isle"}, Round: 1, Generation: 0, Phase: Lobby, Members: []MemberView{}}
	cases := []struct {
		event Event
		want  string
	}{
		{Event{Type: StateEvent, Room: &empty}, `{"type":"state","room":{"id":"id","config":{"game":"shooter","map":"isle"},"round":1,"generation":0,"phase":"lobby","paused":false,"members":[]}}`},
		{Event{Type: SnapshotEvent, Round: 1, Generation: 2, Seq: 3, Data: value(t, `{"x":"<"}`)}, `{"type":"snapshot","round":1,"generation":2,"seq":3,"data":{"x":"<"}}`},
		{Event{Type: InputEvent, Round: 1, Generation: 2, Seq: 3, Slot: 0, Data: value(t, `{}`)}, `{"type":"input","round":1,"generation":2,"seq":3,"slot":0,"data":{}}`},
		{Event{Type: FinishedEvent, Round: 1, Generation: 2, Result: value(t, `null`)}, `{"type":"finished","round":1,"generation":2,"result":null}`},
		{Event{Type: ErrorEvent, Message: "error"}, `{"type":"error","message":"error"}`},
		{Event{Type: ClosedEvent, Reason: "closed"}, `{"type":"closed","reason":"closed"}`},
		{Event{Type: PongEvent}, `{"type":"pong"}`},
	}
	for _, c := range cases {
		raw, e := orderedjson.Marshal(c.event)
		must(t, e)
		if string(raw) != c.want {
			t.Fatalf("%s != %s", raw, c.want)
		}
	}
}
func TestCatalogAssetMatchesFrozenSourceAndUI(t *testing.T) {
	for _, path := range []string{"../../../ui/src/modules/rooms/games/catalog.json", "../../../.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d/ui/src/modules/rooms/games/catalog.json"} {
		raw, e := os.ReadFile(path)
		must(t, e)
		var a, b struct {
			Games map[string]json.RawMessage `json:"games"`
		}
		must(t, json.Unmarshal(raw, &a))
		must(t, json.Unmarshal(catalogJSON, &b))
		ra, e := json.Marshal(a)
		must(t, e)
		rb, e := json.Marshal(b)
		must(t, e)
		if string(ra) != string(rb) {
			t.Fatal("catalog drift", path)
		}
	}
}
func TestPayloadAndSubscriberObjectsCannotMutateInternalResults(t *testing.T) {
	_, _, _, room := fixture(t, Shooter, 1)
	ids := start(t, room)
	a, b := room.Subscribe(), room.Subscribe()
	defer a.Close()
	defer b.Close()
	data := value(t, `{"x":1}`)
	must(t, room.Apply(0, ids[0], Command{Type: Finish, Round: room.View().Round, Generation: room.View().Generation, Result: data}))
	external := data.Interface().(*orderedjson.Object)
	external.Set("x", 99)
	_, e := a.TryRecv()
	must(t, e)
	n, e := a.TryRecv()
	must(t, e)
	n.Event.Result.Interface().(*orderedjson.Object).Set("x", 88)
	_, e = b.TryRecv()
	must(t, e)
	n, e = b.TryRecv()
	must(t, e)
	raw, e := n.Event.Result.MarshalJSON()
	must(t, e)
	if string(raw) != `{"x":1}` {
		t.Fatal("shared payload storage")
	}
}

// Source enum variants are immutable; routing sentinels must not be globals
// that another package can reassign while rooms are active.
const _ Target = All
const _ Target = Guests
