package retention

import (
	"fmt"
	"testing"
)

// Exact-cutoff rows survive: source SQL compares stored TEXT with strict <.
func TestIndependentExactCutoffAndRoomInsertionOrder(t *testing.T) {
	s, r := fixture(t)
	for _, stamp := range []string{ago(91), ago(90), ago(89)} {
		exec(t, s, `INSERT INTO audit_log(id,ts,action) VALUES(?,?,'test')`, stamp, stamp)
	}
	exec(t, s, `INSERT INTO agent_rooms(id,workspace_id,name,created_at,updated_at,message_count,last_message_at) VALUES('room','w','room','x','x',501,'unchanged')`)
	for i := 0; i < 501; i++ {
		stamp := ago(500)
		if i == 0 {
			stamp = ago(0) // Newest timestamp but oldest insertion still goes.
		}
		exec(t, s, `INSERT INTO agent_room_messages(id,room_id,author_kind,author_id,text,created_at) VALUES(?,'room','user','u','x',?)`, fmt.Sprint(i), stamp)
	}
	p := DefaultPolicy()
	p.RoomMessagesKeepPerRoom = 500
	v := prune(t, r, p)
	same(t, v.AuditLog, uint64(1))
	same(t, count(t, s, `SELECT COUNT(*) FROM audit_log WHERE ts=?`, ago(90)), int64(1))
	same(t, v.RoomMessages, uint64(1))
	same(t, count(t, s, `SELECT COUNT(*) FROM agent_room_messages WHERE id='0'`), int64(0))
	same(t, count(t, s, `SELECT message_count FROM agent_rooms WHERE id='room'`), int64(500))
	var last string
	if e := s.Reader.QueryRow(`SELECT last_message_at FROM agent_rooms WHERE id='room'`).Scan(&last); e != nil {
		t.Fatal(e)
	}
	same(t, last, "unchanged")
}
