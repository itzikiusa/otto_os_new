package daemon

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// TestIntegratedConnectorsMongoSchemaCounts64LabelBoundaryMixedScope qualifies
// requester-scoped POST /db/schema/counts on MongoDB at the 64-label cap with
// permitted (db:shop) and denied (db:restricted) collections in one synthetic session.
func TestIntegratedConnectorsMongoSchemaCounts64LabelBoundaryMixedScope(t *testing.T) {
	t.Parallel()
	var listCollHits, countHits, restrictedHits atomic.Int32
	var mu sync.Mutex
	counted := map[string]int{}

	server := testwire.Listen(t, func(conn net.Conn) {
		defer conn.Close()
		for {
			header := make([]byte, 16)
			if _, err := io.ReadFull(conn, header); err != nil {
				return
			}
			length := binary.LittleEndian.Uint32(header)
			if length < 21 || length > 4*1024*1024 {
				return
			}
			body := make([]byte, int(length)-16)
			if _, err := io.ReadFull(conn, body); err != nil {
				return
			}
			opcode := binary.LittleEndian.Uint32(header[12:])
			var raw []byte
			if opcode == 2013 && body[4] == 0 {
				raw = body[5:]
			} else if opcode == 2004 {
				i := 4
				for i < len(body) && body[i] != 0 {
					i++
				}
				if i+9 > len(body) {
					return
				}
				raw = body[i+9:]
			} else {
				return
			}
			docSize := int(binary.LittleEndian.Uint32(raw))
			var cmd bson.D
			if bson.Unmarshal(raw[:docSize], &cmd) != nil || len(cmd) == 0 {
				return
			}
			dbName := ""
			for _, elem := range cmd {
				if elem.Key == "$db" {
					dbName, _ = elem.Value.(string)
				}
			}
			if dbName == "restricted" {
				restrictedHits.Add(1)
			}
			reply := bson.D{{Key: "ok", Value: float64(1)}}
			switch cmd[0].Key {
			case "isMaster", "ismaster", "hello":
				reply = append(reply,
					bson.E{Key: "isWritablePrimary", Value: true},
					bson.E{Key: "helloOk", Value: true},
					bson.E{Key: "minWireVersion", Value: int32(0)},
					bson.E{Key: "maxWireVersion", Value: int32(25)},
					bson.E{Key: "maxBsonObjectSize", Value: int32(16777216)},
					bson.E{Key: "maxMessageSizeBytes", Value: int32(48000000)},
					bson.E{Key: "maxWriteBatchSize", Value: int32(100000)},
				)
			case "listCollections":
				listCollHits.Add(1)
				reply = append(reply, bson.E{Key: "cursor", Value: bson.D{
					{Key: "id", Value: int64(0)},
					{Key: "ns", Value: dbName + ".$cmd.listCollections"},
					{Key: "firstBatch", Value: bson.A{}},
				}})
			case "count":
				countHits.Add(1)
				coll, _ := cmd[0].Value.(string)
				mu.Lock()
				counted[coll]++
				mu.Unlock()
				reply = append(reply, bson.E{Key: "n", Value: int64(10)})
			}
			encoded, err := bson.Marshal(reply)
			if err != nil {
				return
			}
			var resp []byte
			if opcode == 2004 {
				resp = make([]byte, 36)
				binary.LittleEndian.PutUint32(resp[12:], 1)
				binary.LittleEndian.PutUint32(resp[32:], 1)
			} else {
				resp = make([]byte, 21)
				binary.LittleEndian.PutUint32(resp[12:], 2013)
			}
			resp = append(resp, encoded...)
			binary.LittleEndian.PutUint32(resp, uint32(len(resp)))
			binary.LittleEndian.PutUint32(resp[8:], binary.LittleEndian.Uint32(header[4:]))
			if _, err := conn.Write(resp); err != nil {
				return
			}
		}
	})

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "mongo64-root", true)
	scoped, scopedToken := seedAccount(t, f, "mongo64-scoped", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, scoped.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Mongo 64-Label Scope", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, scoped.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	createBody := fmt.Sprintf(`{"name":"Mongo 64 Boundary","kind":"mongodb","params":{"conn_string":"mongodb://127.0.0.1:%d/shop"},"read_only":true}`, server.Port())
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, w, 200)
	var saved connectionsrepo.Connection
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}

	repo := access.NewResourceAccessRepo(f.store)
	pol, err := repo.GetPolicy(ctx, access.Connection, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	shopOnly := []string{"shop"}
	pol.Rules = append(pol.Rules,
		access.AccessRule{ID: "m64-discover", SubjectKind: access.SubjectUser, SubjectID: scoped.ID, Effect: access.Allow, Operations: []string{"discover"}},
		access.AccessRule{ID: "m64-shop", SubjectKind: access.SubjectUser, SubjectID: scoped.ID, Effect: access.Allow, Operations: []string{"db_browse", "db_query"}, Children: &shopOnly},
	)
	if _, err := repo.PutPolicy(ctx, pol, pol.Revision, access.AccessActor{RealUserID: root.ID}); err != nil {
		t.Fatal(err)
	}

	countsPath := "/api/v1/connections/" + saved.ID + "/db/schema/counts"

	// 1. Denied collection path under db:restricted fails closed (403) with 0 wire hits.
	status(t, call(t, handler, "POST", countsPath, `{"path":"db:restricted","labels":["secret_01"]}`, scopedToken, nil), 403)
	if restrictedHits.Load() != 0 || countHits.Load() != 0 {
		t.Fatalf("denied db:restricted reached wire: restricted=%d count=%d", restrictedHits.Load(), countHits.Load())
	}

	// 2. Request 65 unique labels + 1 duplicate under permitted db:shop -> capped strictly at 64.
	labels := make([]string, 0, 66)
	for i := 1; i <= 65; i++ {
		labels = append(labels, fmt.Sprintf("coll_%02d", i))
	}
	labels = append(labels, "coll_01") // duplicate must not double-count
	reqBytes, _ := json.Marshal(map[string]any{"path": "db:shop", "labels": labels})
	wOK := call(t, handler, "POST", countsPath, string(reqBytes), scopedToken, nil)
	status(t, wOK, 200)

	var out struct {
		Counts []struct {
			Label  string `json:"label"`
			Detail string `json:"detail"`
		} `json:"counts"`
	}
	if err := json.Unmarshal(wOK.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Counts) != 64 {
		t.Fatalf("expected 64 capped counts, got %d", len(out.Counts))
	}
	if listCollHits.Load() != 0 {
		t.Fatalf("expected 0 listCollections RPCs via pushdown, got %d", listCollHits.Load())
	}
	if countHits.Load() != 64 {
		t.Fatalf("expected exactly 64 count RPCs (capped from 65 + dup), got %d", countHits.Load())
	}
	mu.Lock()
	_, overflowCounted := counted["coll_65"]
	mu.Unlock()
	if overflowCounted {
		t.Fatal("65th label coll_65 must not be counted beyond 64-label boundary")
	}

	// 3. Re-checking denied db:restricted in the same session STILL returns 403 with 0 restricted wire hits.
	status(t, call(t, handler, "POST", countsPath, `{"path":"db:restricted","labels":[]}`, scopedToken, nil), 403)
	if restrictedHits.Load() != 0 {
		t.Fatalf("restricted db hit after warm permitted session: %d", restrictedHits.Load())
	}
}
