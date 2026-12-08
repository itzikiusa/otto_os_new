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

func TestIntegratedConnectorsMongoSchemaCountsPushdownAndScopedAuthority(t *testing.T) {
	t.Parallel()
	var listCollHits, countHits, restrictedHits atomic.Int32
	var mu sync.Mutex
	countedColls := []string{}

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
				batch := bson.A{
					bson.D{{Key: "name", Value: "orders"}, {Key: "type", Value: "collection"}},
					bson.D{{Key: "name", Value: "events"}, {Key: "type", Value: "collection"}},
					bson.D{{Key: "name", Value: "invoices"}, {Key: "type", Value: "collection"}},
					bson.D{{Key: "name", Value: "audit"}, {Key: "type", Value: "collection"}},
					bson.D{{Key: "name", Value: "sessions"}, {Key: "type", Value: "collection"}},
				}
				reply = append(reply, bson.E{Key: "cursor", Value: bson.D{
					{Key: "id", Value: int64(0)},
					{Key: "ns", Value: dbName + ".$cmd.listCollections"},
					{Key: "firstBatch", Value: batch},
				}})
			case "count":
				countHits.Add(1)
				coll, _ := cmd[0].Value.(string)
				mu.Lock()
				countedColls = append(countedColls, coll)
				mu.Unlock()
				n := int64(42)
				if coll == "orders" {
					n = 1234
				}
				reply = append(reply, bson.E{Key: "n", Value: n})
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

	root, rootToken := seedAccount(t, f, "pushdown-root", true)
	scoped, scopedToken := seedAccount(t, f, "pushdown-scoped", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, scoped.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Mongo Pushdown Counts", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, scoped.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	createBody := fmt.Sprintf(`{"name":"Saved Mongo Pushdown","kind":"mongodb","params":{"conn_string":"mongodb://127.0.0.1:%d/shop"},"read_only":true}`, server.Port())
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
		access.AccessRule{ID: "pd-discover", SubjectKind: access.SubjectUser, SubjectID: scoped.ID, Effect: access.Allow, Operations: []string{"discover"}},
		access.AccessRule{ID: "pd-shop", SubjectKind: access.SubjectUser, SubjectID: scoped.ID, Effect: access.Allow, Operations: []string{"db_browse", "db_query"}, Children: &shopOnly},
	)
	if _, err := repo.PutPolicy(ctx, pol, pol.Revision, access.AccessActor{RealUserID: root.ID}); err != nil {
		t.Fatal(err)
	}

	countsPath := "/api/v1/connections/" + saved.ID + "/db/schema/counts"

	// 1. Out-of-scope db:restricted denied (403) even with empty labels:[], zero wire hits.
	status(t, call(t, handler, "POST", countsPath, `{"path":"db:restricted","labels":[]}`, scopedToken, nil), 403)
	if restrictedHits.Load() != 0 || countHits.Load() != 0 {
		t.Fatalf("restricted path hit peer: restricted=%d counts=%d", restrictedHits.Load(), countHits.Load())
	}

	// 2. Requesting ONLY 1 label ("orders") on a 5-collection DB MUST execute
	//    0 listCollections RPCs and EXACTLY 1 count RPC (narrowed pushdown!).
	wOne := call(t, handler, "POST", countsPath, `{"path":"db:shop","labels":["orders"]}`, scopedToken, nil)
	status(t, wOne, 200)
	if wOne.Body.String() != `{"counts":[{"label":"orders","detail":"1.2K"}]}` {
		t.Fatalf("unexpected pushdown response: %s", wOne.Body.String())
	}
	if listCollHits.Load() != 0 || countHits.Load() != 1 {
		t.Fatalf("expected 0 listCollections and 1 count RPC via pushdown, got listCollections=%d count=%d", listCollHits.Load(), countHits.Load())
	}
	mu.Lock()
	gotColls := append([]string(nil), countedColls...)
	mu.Unlock()
	if len(gotColls) != 1 || gotColls[0] != "orders" {
		t.Fatalf("expected only 'orders' counted, got %v", gotColls)
	}
}
