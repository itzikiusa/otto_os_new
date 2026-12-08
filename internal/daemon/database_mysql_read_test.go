package daemon

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/secrets"
	"otto/internal/sqlast"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func recordedMySQLSQLWorker(t *testing.T) sqlast.WorkerStarter {
	t.Helper()
	type recordedCase struct {
		Dialect       sqlast.Dialect      `json:"dialect"`
		SQL           string              `json:"sql"`
		Unescape      *bool               `json:"unescape"`
		RetainPartial *bool               `json:"retain_partial"`
		Result        json.RawMessage     `json:"result"`
		Error         *sqlast.WorkerError `json:"error"`
	}
	loadCases := func(rel ...string) []recordedCase {
		raw, err := os.ReadFile(filepath.Join(rel...))
		if err != nil {
			t.Fatalf("read pinned mysql sqlast fixture %v: %v", rel, err)
		}
		var doc struct {
			Cases []recordedCase `json:"cases"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("decode pinned mysql sqlast fixture %v: %v", rel, err)
		}
		return doc.Cases
	}

	type parseKey struct {
		dialect sqlast.Dialect
		sql     string
	}
	parseTable := map[parseKey]json.RawMessage{}
	for _, c := range loadCases("..", "dbdrivers", "sqlaccess", "testdata", "parser-documents.json") {
		if c.Dialect == sqlast.Mysql && c.Error == nil {
			parseTable[parseKey{dialect: c.Dialect, sql: c.SQL}] = c.Result
		}
	}

	type tokKey struct {
		dialect       sqlast.Dialect
		sql           string
		unescape      bool
		retainPartial bool
	}
	tokTable := map[tokKey]json.RawMessage{}
	for _, c := range loadCases("..", "dbdrivers", "mysql", "testdata", "mysql-local-infile.json") {
		if c.Error != nil {
			continue
		}
		unescape := true
		if c.Unescape != nil {
			unescape = *c.Unescape
		}
		retain := false
		if c.RetainPartial != nil {
			retain = *c.RetainPartial
		}
		tokTable[tokKey{dialect: c.Dialect, sql: c.SQL, unescape: unescape, retainPartial: retain}] = c.Result
		// SELECT 1 has identical sqlparser-rs 0.63.0 tokens (SELECT, Space, Number("1"))
		// across MySQL, ClickHouse, and Generic dialects.
		if c.Dialect == sqlast.Mysql && c.SQL == "SELECT 1" {
			tokTable[tokKey{dialect: sqlast.Generic, sql: c.SQL, unescape: true, retainPartial: false}] = c.Result
		}
	}

	return func(context.Context, string) (sqlast.Worker, error) {
		peerIn, input := io.Pipe()
		output, peerOut := io.Pipe()
		w := &recordedSQLASTWorker{input: input, output: output, peerIn: peerIn, peerOut: peerOut, done: make(chan struct{})}
		go func() {
			defer w.Kill()
			for {
				frame, err := sqlast.ReadFrame(peerIn, sqlast.MaxChunkBytes)
				if err != nil {
					return
				}
				var req sqlast.Request
				if json.Unmarshal(frame, &req) != nil {
					return
				}
				var body []byte
				if req.Op == "parse" || req.Op == "tokenize" || req.Op == "format" {
					body, err = io.ReadAll(sqlast.NewChunkReader(peerIn, sqlast.MaxChunkBytes))
					if err != nil {
						return
					}
				}
				status := "result"
				var payload []byte
				switch req.Op {
				case "hello":
					payload = []byte(`{"parser_version":"` + sqlast.ParserVersion + `"}`)
				case "parse":
					if res, ok := parseTable[parseKey{dialect: req.Dialect, sql: string(body)}]; ok {
						payload = res
					} else {
						status = "error"
						payload, _ = json.Marshal(sqlast.WorkerError{Kind: "syntax", Message: "unrecorded mysql parse fixture SQL: " + string(body)})
					}
				case "tokenize":
					unescape, retain := true, false
					if req.Options != nil {
						unescape = req.Options.Unescape
						retain = req.Options.RetainPartial
					}
					if res, ok := tokTable[tokKey{dialect: req.Dialect, sql: string(body), unescape: unescape, retainPartial: retain}]; ok {
						payload = res
					} else {
						status = "error"
						payload, _ = json.Marshal(sqlast.WorkerError{Kind: "tokenize", Message: "unrecorded mysql tokenize fixture SQL: " + string(body)})
					}
				default:
					status = "error"
					payload, _ = json.Marshal(sqlast.WorkerError{Kind: "protocol", Message: "unsupported op in mysql fixture: " + req.Op})
				}
				hdr, _ := json.Marshal(map[string]any{"protocol": sqlast.ProtocolVersion, "id": req.ID, "status": status})
				if sqlast.WriteFrame(peerOut, hdr, sqlast.MaxChunkBytes) != nil {
					return
				}
				if sqlast.WriteChunks(peerOut, bytes.NewReader(payload), sqlast.MaxChunkBytes) != nil {
					return
				}
			}
		}()
		return w, nil
	}
}

func mysqlNativeScramble(salt []byte, password string) []byte {
	h1 := sha1.Sum([]byte(password))
	h2 := sha1.Sum(h1[:])
	h := sha1.New()
	h.Write(salt)
	h.Write(h2[:])
	out := h.Sum(nil)
	for i := range out {
		out[i] ^= h1[i]
	}
	return out
}

func mysqlFixtureReadPacket(r io.Reader) ([]byte, byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, 0, err
	}
	n := int(hdr[0]) | int(hdr[1])<<8 | int(hdr[2])<<16
	if n > 1024*1024 {
		return nil, 0, fmt.Errorf("oversize mysql fixture packet: %d", n)
	}
	p := make([]byte, n)
	_, err := io.ReadFull(r, p)
	return p, hdr[3], err
}

func mysqlFixtureWritePacket(w io.Writer, seq byte, payload []byte) error {
	hdr := []byte{byte(len(payload)), byte(len(payload) >> 8), byte(len(payload) >> 16), seq}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func mysqlFixtureLenEncString(v string) []byte {
	n := uint64(len(v))
	var head []byte
	switch {
	case n < 251:
		head = []byte{byte(n)}
	case n < 1<<16:
		head = []byte{252, byte(n), byte(n >> 8)}
	case n < 1<<24:
		head = []byte{253, byte(n), byte(n >> 8), byte(n >> 16)}
	default:
		head = binary.LittleEndian.AppendUint64([]byte{254}, n)
	}
	return append(head, []byte(v)...)
}

func mysqlFixtureErrorPacket(errno uint16, sqlState, msg string) []byte {
	b := []byte{0xff, byte(errno), byte(errno >> 8), '#'}
	b = append(b, []byte(sqlState)...)
	return append(b, []byte(msg)...)
}

type mysqlFixtureCol struct {
	name      string
	fieldType byte
	charset   byte
}

func mysqlFixtureWriteResultSet(w io.Writer, startSeq byte, cols []mysqlFixtureCol, rows [][]string) error {
	packets := make([][]byte, 0, len(cols)+len(rows)+3)
	packets = append(packets, []byte{byte(len(cols))})
	for _, col := range cols {
		var def []byte
		for _, s := range []string{"def", "", "", "", col.name, ""} {
			def = append(def, mysqlFixtureLenEncString(s)...)
		}
		cs := col.charset
		if cs == 0 {
			cs = 45 // utf8mb4
		}
		ft := col.fieldType
		if ft == 0 {
			ft = 253 // VARCHAR
		}
		def = append(def, 12, cs, 0, 255, 0, 0, 0, ft, 0, 0, 0, 0, 0)
		packets = append(packets, def)
	}
	packets = append(packets, []byte{0xfe, 0, 0, 2, 0})
	for _, row := range rows {
		var data []byte
		for _, cell := range row {
			data = append(data, mysqlFixtureLenEncString(cell)...)
		}
		packets = append(packets, data)
	}
	packets = append(packets, []byte{0xfe, 0, 0, 2, 0})
	for i, p := range packets {
		if err := mysqlFixtureWritePacket(w, startSeq+byte(i), p); err != nil {
			return err
		}
	}
	return nil
}

type syntheticMariaDBPeer struct {
	server           *testwire.Server
	expectedUser     string
	expectedSecret   string
	expectedDB       string
	version          string
	connections      atomic.Int32
	authVerified     atomic.Int32
	clientCaps       atomic.Uint32
	combinedFallback atomic.Int32
	useAppHits       atomic.Int32
	txStarts         atomic.Int32
	rollbacks        atomic.Int32
	queryHits        atomic.Int32
	explainHits      atomic.Int32
	writeHits        atomic.Int32
	mu               sync.Mutex
	queries          []string
}

func startSyntheticMariaDBPeer(t *testing.T, user, secret, db, version string) *syntheticMariaDBPeer {
	t.Helper()
	p := &syntheticMariaDBPeer{
		expectedUser:   user,
		expectedSecret: secret,
		expectedDB:     db,
		version:        version,
	}
	p.server = testwire.Listen(t, func(c net.Conn) {
		p.connections.Add(1)
		p.serve(c)
	})
	return p
}

func (p *syntheticMariaDBPeer) serve(c net.Conn) {
	defer c.Close()
	const salt1 = "12345678"
	const salt2 = "abcdefghijkl"
	salt := []byte(salt1 + salt2)
	// Standard MySQL 4.1 + CLIENT_CONNECT_WITH_DB (8) + multi-statement/multi-results.
	caps := uint32(1 | 2 | 4 | 8 | 128 | 512 | 8192 | 32768 | 65536 | 131072 | 524288 | 1048576 | 2097152)

	hello := []byte{10}
	hello = append(hello, []byte(p.version+"\x00")...)
	hello = binary.LittleEndian.AppendUint32(hello, 42)
	hello = append(hello, []byte(salt1+"\x00")...)
	hello = binary.LittleEndian.AppendUint16(hello, uint16(caps))
	hello = append(hello, 45)
	hello = binary.LittleEndian.AppendUint16(hello, 2)
	hello = binary.LittleEndian.AppendUint16(hello, uint16(caps>>16))
	hello = append(hello, 21)
	hello = append(hello, make([]byte, 10)...)
	hello = append(hello, []byte(salt2+"\x00mysql_native_password\x00")...)
	if mysqlFixtureWritePacket(c, 0, hello) != nil {
		return
	}

	authPkt, seq, err := mysqlFixtureReadPacket(c)
	if err != nil || len(authPkt) < 34 {
		return
	}
	clientCaps := binary.LittleEndian.Uint32(authPkt[:4])
	p.clientCaps.Store(clientCaps)
	rest := authPkt[32:]
	userEnd := bytes.IndexByte(rest, 0)
	if userEnd < 0 {
		_ = mysqlFixtureWritePacket(c, seq+1, mysqlFixtureErrorPacket(1045, "28000", "malformed username"))
		return
	}
	gotUser := string(rest[:userEnd])
	rest = rest[userEnd+1:]
	if len(rest) < 1 {
		_ = mysqlFixtureWritePacket(c, seq+1, mysqlFixtureErrorPacket(1045, "28000", "missing auth response"))
		return
	}
	authLen := int(rest[0])
	if len(rest) < 1+authLen {
		_ = mysqlFixtureWritePacket(c, seq+1, mysqlFixtureErrorPacket(1045, "28000", "truncated auth response"))
		return
	}
	gotAuth := rest[1 : 1+authLen]
	rest = rest[1+authLen:]
	gotDB := ""
	if clientCaps&8 != 0 {
		dbEnd := bytes.IndexByte(rest, 0)
		if dbEnd < 0 {
			_ = mysqlFixtureWritePacket(c, seq+1, mysqlFixtureErrorPacket(1045, "28000", "malformed database name"))
			return
		}
		gotDB = string(rest[:dbEnd])
	}
	wantAuth := mysqlNativeScramble(salt, p.expectedSecret)
	if gotUser != p.expectedUser || !bytes.Equal(gotAuth, wantAuth) || (p.expectedDB != "" && gotDB != p.expectedDB) {
		_ = mysqlFixtureWritePacket(c, seq+1, mysqlFixtureErrorPacket(1045, "28000", "Access denied for fixture user"))
		return
	}
	p.authVerified.Add(1)
	if mysqlFixtureWritePacket(c, seq+1, []byte{0, 0, 0, 2, 0, 0, 0}) != nil {
		return
	}

	for {
		pkt, _, err := mysqlFixtureReadPacket(c)
		if err != nil || len(pkt) == 0 {
			return
		}
		switch pkt[0] {
		case 1: // COM_QUIT
			return
		case 14: // COM_PING
			if mysqlFixtureWritePacket(c, 1, []byte{0, 0, 0, 2, 0, 0, 0}) != nil {
				return
			}
		case 3: // COM_QUERY
			q := string(pkt[1:])
			p.mu.Lock()
			p.queries = append(p.queries, q)
			p.mu.Unlock()
			upper := strings.ToUpper(strings.TrimSpace(q))
			switch {
			case strings.Contains(q, "information_schema_stats_expiry"):
				// MariaDB rejects MySQL 8's information_schema_stats_expiry; driver falls back to SET time_zone.
				if strings.Contains(q, "SET time_zone") {
					p.combinedFallback.Add(1)
				}
				if mysqlFixtureWritePacket(c, 1, mysqlFixtureErrorPacket(1193, "HY000", "Unknown system variable 'information_schema_stats_expiry'")) != nil {
					return
				}
			case strings.HasPrefix(upper, "DELETE ") || strings.HasPrefix(upper, "INSERT ") || strings.HasPrefix(upper, "UPDATE ") || strings.HasPrefix(upper, "DROP "):
				p.writeHits.Add(1)
				if mysqlFixtureWritePacket(c, 1, mysqlFixtureErrorPacket(1142, "42000", "fixture read-only peer refused write")) != nil {
					return
				}
			case q == "START TRANSACTION READ ONLY":
				p.txStarts.Add(1)
				if mysqlFixtureWritePacket(c, 1, []byte{0, 0, 0, 2, 0, 0, 0}) != nil {
					return
				}
			case q == "ROLLBACK":
				p.rollbacks.Add(1)
				if mysqlFixtureWritePacket(c, 1, []byte{0, 0, 0, 2, 0, 0, 0}) != nil {
					return
				}
			case q == "USE `app`; SELECT CONNECTION_ID(), DATABASE()":
				p.useAppHits.Add(1)
				// Real MySQL/MariaDB multi-statement wire sequence: OK with SERVER_MORE_RESULTS_EXISTS (0x000a),
				// followed immediately by the SELECT result set starting at sequence 2.
				if mysqlFixtureWritePacket(c, 1, []byte{0, 0, 0, 10, 0, 0, 0}) != nil {
					return
				}
				if mysqlFixtureWriteResultSet(c, 2, []mysqlFixtureCol{{name: "CONNECTION_ID()"}, {name: "DATABASE()"}}, [][]string{{"42", "app"}}) != nil {
					return
				}
			case strings.EqualFold(strings.TrimSpace(q), "SELECT VERSION()"):
				if mysqlFixtureWriteResultSet(c, 1, []mysqlFixtureCol{{name: "VERSION()"}}, [][]string{{p.version}}) != nil {
					return
				}
			case strings.Contains(q, "FROM information_schema.schemata"):
				if mysqlFixtureWriteResultSet(c, 1, []mysqlFixtureCol{{name: "schema_name"}}, [][]string{{"app"}, {"mysql"}}) != nil {
					return
				}
			case q == "SELECT 1 LIMIT 3":
				p.queryHits.Add(1)
				cols := []mysqlFixtureCol{{name: "id", fieldType: 3, charset: 63}, {name: "label", fieldType: 253, charset: 45}}
				rows := [][]string{{"1", "alpha"}, {"2", "beta"}, {"3", "gamma"}}
				if mysqlFixtureWriteResultSet(c, 1, cols, rows) != nil {
					return
				}
			case q == "SELECT 1 LIMIT 201":
				p.queryHits.Add(1)
				cols := []mysqlFixtureCol{{name: "id", fieldType: 3, charset: 63}, {name: "label", fieldType: 253, charset: 45}}
				rows := [][]string{{"1", "gamma"}}
				if mysqlFixtureWriteResultSet(c, 1, cols, rows) != nil {
					return
				}
			case q == "EXPLAIN FORMAT=JSON SELECT 1":
				p.explainHits.Add(1)
				planJSON := `{"query_block":{"select_id":1,"table":{"table_name":"t","access_type":"ALL","rows_examined_per_scan":5}}}`
				if mysqlFixtureWriteResultSet(c, 1, []mysqlFixtureCol{{name: "EXPLAIN"}}, [][]string{{planJSON}}) != nil {
					return
				}
			default:
				if mysqlFixtureWritePacket(c, 1, []byte{0, 0, 0, 2, 0, 0, 0}) != nil {
					return
				}
			}
		default:
			_ = mysqlFixtureWritePacket(c, 1, mysqlFixtureErrorPacket(1047, "08S01", fmt.Sprintf("unsupported mysql fixture command %d", pkt[0])))
			return
		}
	}
}

func TestIntegratedConnectorsSavedMySQLMariaDBReadNormalProof(t *testing.T) {
	t.Parallel()
	const expectedUser = "maria_reader"
	const expectedSecret = "fixture-mariadb-secret"
	const expectedDB = "app"
	const serverVersion = "11.4.2-MariaDB-otto-fixture"

	peer := startSyntheticMariaDBPeer(t, expectedUser, expectedSecret, expectedDB, serverVersion)

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.sqlWorkerStart = recordedMySQLSQLWorker(t)
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "mysql-root", true)
	viewer, viewerToken := seedAccount(t, f, "mysql-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Connectors MySQL MariaDB Read", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	// Create saved MySQL/MariaDB connection with secret reference via real HTTP route.
	createBody := fmt.Sprintf(`{"name":"Saved MariaDB ReadOnly","kind":"mysql","params":{"host":"127.0.0.1","port":%d,"user":%q,"db":%q},"secret":%q,"read_only":true}`, peer.server.Port(), expectedUser, expectedDB, expectedSecret)
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), expectedSecret) {
		t.Fatalf("saved connection response disclosed raw secret: %s", w.Body.String())
	}
	var saved connectionsrepo.Connection
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if saved.ID == "" || saved.SecretRef == nil || !saved.ReadOnly {
		t.Fatalf("unexpected saved MySQL connection metadata: %+v", saved)
	}
	storedSecret, found, err := f.options.Secrets.Get(*saved.SecretRef)
	if err != nil || !found || storedSecret != expectedSecret {
		t.Fatalf("secret store did not retain MySQL secret reference: found=%v err=%v", found, err)
	}
	pol, err := access.NewResourceAccessRepo(f.store).GetPolicy(ctx, access.Connection, saved.ID)
	if err != nil || pol.Mode != access.Enforced {
		t.Fatalf("new saved MySQL connection must keep enforced default policy: %+v err=%v", pol, err)
	}

	base := "/api/v1/connections/" + saved.ID + "/db/"

	// Authorization denials reach zero MySQL/MariaDB wire dials.
	status(t, call(t, handler, "POST", base+"query", `{"statement":"SELECT 1","read_only":true}`, "", nil), 401)
	status(t, call(t, handler, "POST", base+"query", `{"statement":"SELECT 1","read_only":true}`, viewerToken, nil), 404)
	if peer.connections.Load() != 0 || peer.queryHits.Load() != 0 {
		t.Fatalf("unauthorized callers reached MySQL peer: conns=%d queries=%d", peer.connections.Load(), peer.queryHits.Load())
	}

	// Capabilities and saved-connection + DB Explorer native tests share the native pool & SecretRef.
	w = call(t, handler, "GET", base+"capabilities", "", rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"engine":"mysql"`) || !strings.Contains(w.Body.String(), `"default_port":3306`) {
		t.Fatalf("unexpected MySQL capabilities: %s", w.Body.String())
	}

	w = call(t, handler, "POST", "/api/v1/connections/"+saved.ID+"/test", "", rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"ok":true`) || !strings.Contains(w.Body.String(), serverVersion) {
		t.Fatalf("saved connection native MySQL test failed: %s", w.Body.String())
	}

	w = call(t, handler, "POST", base+"test", "", rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"ok":true`) || !strings.Contains(w.Body.String(), `"server_version":"`+serverVersion+`"`) {
		t.Fatalf("db/test native MySQL probe failed: %s", w.Body.String())
	}
	if peer.connections.Load() != 1 || peer.authVerified.Load() != 1 || peer.combinedFallback.Load() != 1 {
		t.Fatalf("expected pooled MariaDB test with fallback: conns=%d auth=%d fallback=%d", peer.connections.Load(), peer.authVerified.Load(), peer.combinedFallback.Load())
	}
	if peer.clientCaps.Load()&128 != 0 {
		t.Fatalf("shared MySQL pool must not advertise CLIENT_LOCAL_FILES: caps=0x%x", peer.clientCaps.Load())
	}

	// Schema root lists databases over the native MySQL wire.
	w = call(t, handler, "GET", base+"schema", "", rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"db:app"`) {
		t.Fatalf("unexpected MySQL schema root: %s", w.Body.String())
	}

	// Authorized read-only query resolves SecretRef, runs USE `app`; SELECT CONNECTION_ID(), DATABASE(),
	// wraps SELECT 1 LIMIT 3 in START TRANSACTION READ ONLY + ROLLBACK, and auto-limits to 2 rows.
	w = call(t, handler, "POST", base+"query", `{"statement":"SELECT 1","max_rows":2,"node":"db:app","read_only":true}`, rootToken, nil)
	status(t, w, 200)
	var single struct {
		Rows        [][]any `json:"rows"`
		Truncated   bool    `json:"truncated"`
		AutoLimited *uint64 `json:"auto_limited"`
		Stats       struct {
			RowCount uint64 `json:"row_count"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &single); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(single.Rows) != 2 || !single.Truncated || single.AutoLimited == nil || *single.AutoLimited != 2 || single.Stats.RowCount != 2 {
		t.Fatalf("unexpected MySQL governed read result: %+v raw=%s", single, w.Body.String())
	}
	if fmt.Sprint(single.Rows[0][0]) != "1" || single.Rows[0][1] != "alpha" || fmt.Sprint(single.Rows[1][0]) != "2" || single.Rows[1][1] != "beta" {
		t.Fatalf("unexpected MySQL decoded row values: %#v", single.Rows)
	}
	if peer.useAppHits.Load() != 1 || peer.txStarts.Load() != 1 || peer.rollbacks.Load() != 1 || peer.queryHits.Load() != 1 || peer.writeHits.Load() != 0 {
		t.Fatalf("unexpected wire counters after read: use=%d tx=%d rollback=%d queries=%d writes=%d", peer.useAppHits.Load(), peer.txStarts.Load(), peer.rollbacks.Load(), peer.queryHits.Load(), peer.writeHits.Load())
	}
	connsAfterQuery := peer.connections.Load()

	// Read-only policy refuses DELETE and side-effecting SLEEP before touching the MySQL peer.
	for _, stmt := range []string{"DELETE FROM t", "SELECT SLEEP(100)"} {
		w = call(t, handler, "POST", base+"query", fmt.Sprintf(`{"statement":%q,"read_only":true}`, stmt), rootToken, nil)
		status(t, w, 403)
		if !strings.Contains(w.Body.String(), "read_only:") {
			t.Fatalf("expected read_only refusal for %q: %s", stmt, w.Body.String())
		}
	}
	if peer.writeHits.Load() != 0 || peer.queryHits.Load() != 1 {
		t.Fatalf("refused statements touched MySQL peer: queries=%d writes=%d", peer.queryHits.Load(), peer.writeHits.Load())
	}

	// Query plan runs EXPLAIN FORMAT=JSON inside a read-only transaction reusing the db_query pool.
	w = call(t, handler, "POST", base+"query-plan", `{"statement":"SELECT 1","node":"db:app"}`, rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"engine":"mysql"`) || !strings.Contains(w.Body.String(), `"query_block"`) {
		t.Fatalf("unexpected MySQL query-plan result: %s", w.Body.String())
	}
	if peer.explainHits.Load() != 1 || peer.txStarts.Load() != 2 || peer.rollbacks.Load() != 2 || peer.connections.Load() != connsAfterQuery {
		t.Fatalf("query-plan did not reuse db_query pool/tx bounds: explain=%d tx=%d rb=%d conns=%d want=%d", peer.explainHits.Load(), peer.txStarts.Load(), peer.rollbacks.Load(), peer.connections.Load(), connsAfterQuery)
	}

	// MCP read-only query runs through the same secret-backed native MySQL pool with masking enabled.
	w = call(t, handler, "POST", base+"mcp-query", `{"statement":"SELECT 1","node":"db:app"}`, rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"gamma"`) || !strings.Contains(w.Body.String(), `"masked":true`) {
		t.Fatalf("unexpected MySQL mcp-query result: %s", w.Body.String())
	}
	if peer.queryHits.Load() != 2 || peer.txStarts.Load() != 3 || peer.rollbacks.Load() != 3 || peer.writeHits.Load() != 0 || peer.connections.Load() != connsAfterQuery {
		t.Fatalf("unexpected counters after mcp-query: queries=%d tx=%d rb=%d writes=%d conns=%d want=%d", peer.queryHits.Load(), peer.txStarts.Load(), peer.rollbacks.Load(), peer.writeHits.Load(), peer.connections.Load(), connsAfterQuery)
	}

	// Patch #7 merged history route exposes MySQL reads to owner and hides them from unauthorized viewer.
	w = call(t, handler, "GET", "/api/v1/db/history?connection_id="+url.QueryEscape(saved.ID), "", rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "Saved MariaDB ReadOnly") || !strings.Contains(w.Body.String(), "SELECT 1") {
		t.Fatalf("merged history missed recorded MySQL reads: %s", w.Body.String())
	}
	w = call(t, handler, "GET", "/api/v1/db/history?connection_id="+url.QueryEscape(saved.ID), "", viewerToken, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), "Saved MariaDB ReadOnly") || !strings.Contains(w.Body.String(), `"skipped":1`) {
		t.Fatalf("unauthorized viewer leaked MySQL history: %s", w.Body.String())
	}
}
