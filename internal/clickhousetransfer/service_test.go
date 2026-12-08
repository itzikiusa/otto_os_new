package clickhousetransfer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/mongodb"
	"otto/internal/dbdrivers/mysql"
	"otto/internal/dbdrivers/postgres"
	"otto/internal/dbdrivers/redis"
	"otto/internal/dbviewer"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/sqlast"
	"otto/internal/state"
)

func actualTransferService(t *testing.T, peer string) (*Service, *state.Store, string, string, string) {
	t.Helper()
	binary := os.Getenv("OTTO_SQL_AST_TEST_BINARY")
	if binary == "" {
		binary = "/Users/otto-dev/claude_ade_new/.cache/rust/sql-ast/debug/otto-sql-ast"
	}
	if _, e := os.Stat(binary); e != nil {
		t.Fatalf("owned syntax worker unavailable: %v", e)
	}
	parser, e := sqlast.NewClient(sqlast.ClientOptions{Executable: binary, RequestTimeout: 5 * time.Second, IdleTimeout: time.Second, QueueCapacity: 8})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = parser.Close() })
	root := t.TempDir()
	store, e := transferFeatureFixtures.Clone(context.Background(), root)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = store.Close() })
	user, e := identity.New(store).Create(context.Background(), "owner", "private-fixture-hash", "owner", true)
	if e != nil {
		t.Fatal(e)
	}
	other, e := identity.New(store).Create(context.Background(), "denied", "private-fixture-hash", "denied", false)
	if e != nil {
		t.Fatal(e)
	}
	ch, e := clickhouse.New(parser)
	if e != nil {
		t.Fatal(e)
	}
	my, e := mysql.New(parser)
	if e != nil {
		t.Fatal(e)
	}
	pg, e := postgres.New(parser)
	if e != nil {
		t.Fatal(e)
	}
	rd, e := redis.New()
	if e != nil {
		t.Fatal(e)
	}
	registry, e := dbviewer.NewRegistry(my, rd, mongodb.New(parser), ch, pg)
	if e != nil {
		t.Fatal(e)
	}
	db, e := dbviewer.New(store, dbviewer.Options{Registry: registry, Secrets: secrets.NewFileStore(filepath.Join(root, "secrets")), Parser: parser})
	if e != nil {
		t.Fatal(e)
	}
	u, _ := url.Parse(peer)
	port, _ := strconv.Atoi(u.Port())
	params, _ := json.Marshal(map[string]any{"host": u.Hostname(), "port": port, "transport": "http", "user": "default"})
	conn, e := connectionsrepo.New(store).Create(context.Background(), connectionsrepo.NewConnection{Name: "owned HTTP ClickHouse peer", Kind: connectionsrepo.Clickhouse, Params: params, CreatedBy: user.ID})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = db.CloseConnection(context.Background(), conn.ID) })
	spools, e := NewSpooler(filepath.Join(root, "spool"), 1024)
	if e != nil {
		t.Fatal(e)
	}
	urls, e := NewURLTransport(&http.Client{})
	if e != nil {
		t.Fatal(e)
	}
	svc, e := New(Options{Database: db, Store: store, URLs: urls, Spools: spools})
	if e != nil {
		t.Fatal(e)
	}
	return svc, store, conn.ID, user.ID, other.ID
}
func framedPeer(t *testing.T, payload []byte, fail bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		query := r.URL.Query().Get("query") + string(raw)
		if strings.Contains(query, "output_format_json_map_as_array_of_tuples") {
			_, _ = io.WriteString(w, "0\n")
			return
		}
		if strings.Contains(query, "getSetting('readonly')") {
			_, _ = io.WriteString(w, "1\n")
			return
		}
		if strings.Contains(query, "system.formats") {
			_, _ = io.WriteString(w, `{"meta":[{"name":"name","type":"String"},{"name":"is_input","type":"UInt8"},{"name":"is_output","type":"UInt8"}],"data":[["RowBinary",1,1]],"rows":1}`)
			return
		}
		if strings.Contains(query, "system.settings") {
			_, _ = io.WriteString(w, `{"meta":[{"name":"name","type":"String"}],"data":[["framing_output_format"]],"rows":1}`)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson; charset=UTF-8; payload=base64")
		_, _ = io.WriteString(w, `{"packet":"data","data":"`+base64.StdEncoding.EncodeToString(payload)+`"}`+"\n")
		if fail {
			_, _ = io.WriteString(w, `{"packet":"exception","exception":{"code":395,"message":"private upstream failure"}}`+"\n")
			return
		}
		_, _ = io.WriteString(w, `{"packet":"progress","progress":{"read_rows":"1","read_bytes":"4","result_rows":"1","result_bytes":"4","elapsed_ns":"100"}}`+"\n")
	}))
}
func TestActualDBExportPreservesBinaryAndNeverUploadsFailedQuery(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(strconv.FormatBool(fail), func(t *testing.T) {
			payload := []byte{0xff, 0, 1, 2}
			source := framedPeer(t, payload, fail)
			defer source.Close()
			var calls atomic.Int32
			var got []byte
			dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				got, _ = io.ReadAll(r.Body)
				w.WriteHeader(200)
			}))
			defer dest.Close()
			svc, _, conn, user, _ := actualTransferService(t, source.URL)
			ctx := auth.WithRequestCredential(context.Background(), auth.RequestCredential{})
			result, uploaded, e := svc.ExportURL(ctx, conn, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT toUInt32(33620223)", Options: clickhouse.RawOptions{Format: "RowBinary"}}, aws.S3SignedURL{Method: "PUT", URL: dest.URL})
			if fail {
				if e == nil || calls.Load() != 0 {
					t.Fatalf("failed query uploaded, calls=%d result=%+v err=%v", calls.Load(), result, e)
				}
			} else if e != nil || calls.Load() != 1 || string(got) != string(payload) || uploaded.Bytes != 4 || result.Completion != "framed-final-progress" {
				t.Fatalf("actual export %+v %+v %x %v", result, uploaded, got, e)
			}
		})
	}
}
func TestActualDBScopeDenialPreventsSourceURLRead(t *testing.T) {
	source := framedPeer(t, nil, false)
	defer source.Close()
	svc, _, conn, _, denied := actualTransferService(t, source.URL)
	var reads atomic.Int32
	objects := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reads.Add(1); _, _ = w.Write([]byte{1}) }))
	defer objects.Close()
	_, e := svc.ImportURL(context.Background(), conn, denied, clickhouse.RawImportRequest{Database: "default", Table: "target", Options: clickhouse.RawOptions{Format: "RowBinary"}}, aws.S3SignedURL{Method: "GET", URL: objects.URL}, false)
	if e == nil || reads.Load() != 0 {
		t.Fatalf("unauthorized read source calls=%d err=%v", reads.Load(), e)
	}
}

var _ model.Driver = (*clickhouse.Driver)(nil)

func taggedPeer(t *testing.T, payload []byte, lateFailure bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const tag = "0123456789ABCDEF"
		w.Header().Set("X-ClickHouse-Exception-Tag", tag)
		raw, _ := io.ReadAll(r.Body)
		query := r.URL.Query().Get("query") + string(raw)
		switch {
		case strings.Contains(query, "output_format_json_map_as_array_of_tuples"):
			_, _ = io.WriteString(w, "0\n")
			return
		case strings.Contains(query, "getSetting('readonly')"):
			_, _ = io.WriteString(w, "1\n")
			return
		case strings.Contains(query, "system.formats"):
			_, _ = io.WriteString(w, `{"meta":[{"name":"name","type":"String"},{"name":"is_input","type":"UInt8"},{"name":"is_output","type":"UInt8"}],"data":[["RowBinary",1,1]],"rows":1}`)
			return
		case strings.Contains(query, "system.settings"):
			_, _ = io.WriteString(w, `{"meta":[{"name":"name","type":"String"}],"data":[],"rows":0}`)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(payload)
		if lateFailure {
			message := "Code: 395. DB::Exception: verified late failure\n"
			_, _ = io.WriteString(w, "\r\n__exception__\r\n"+tag+"\r\n"+message+strconv.Itoa(len(message))+" "+tag+"\r\n__exception__\r\n")
		}
	}))
}
func TestActualDBTaggedHTTPPublishesVerifiedBinaryAndEmptyArtifacts(t *testing.T) {
	for _, payload := range [][]byte{{0xff, 0, 1, 2}, {}} {
		t.Run(strconv.Itoa(len(payload)), func(t *testing.T) {
			source := taggedPeer(t, payload, false)
			defer source.Close()
			var calls atomic.Int32
			var got []byte
			destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); got, _ = io.ReadAll(r.Body) }))
			defer destination.Close()
			s, _, conn, user, _ := actualTransferService(t, source.URL)
			defer s.Close()
			result, uploaded, e := s.ExportURL(auth.WithRequestCredential(context.Background(), auth.RequestCredential{}), conn, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT toUInt32(33620223)", Options: clickhouse.RawOptions{Format: "RowBinary"}}, aws.S3SignedURL{Method: "PUT", URL: destination.URL})
			if e != nil || result.Completion != "tagged-http-eof" || calls.Load() != 1 || string(got) != string(payload) || uploaded.Bytes != uint64(len(payload)) {
				t.Fatalf("verified tag export %+v %+v calls%d err%v", result, uploaded, calls.Load(), e)
			}
		})
	}
}
func TestActualDBTaggedLateExceptionNeverPublishesPrefix(t *testing.T) {
	source := taggedPeer(t, []byte(strings.Repeat("x", 64*1024)), true)
	defer source.Close()
	var puts atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { puts.Add(1) }))
	defer destination.Close()
	s, _, conn, user, _ := actualTransferService(t, source.URL)
	defer s.Close()
	s.spools.maximum = 128 * 1024
	_, _, e := s.ExportURL(auth.WithRequestCredential(context.Background(), auth.RequestCredential{}), conn, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT toUInt8(120) FROM numbers(65536)", Options: clickhouse.RawOptions{Format: "RowBinary"}}, aws.S3SignedURL{Method: "PUT", URL: destination.URL})
	if e == nil || puts.Load() != 0 {
		t.Fatalf("late tagged failure published%d err%v", puts.Load(), e)
	}
	entries, err := os.ReadDir(s.spools.root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("partial spool not cleaned %v %v", entries, err)
	}
}

func TestExportRechecksActualActorAfterDestinationAcknowledgement(t *testing.T) {
	source := framedPeer(t, []byte{0xff, 0, 1, 2}, false)
	defer source.Close()
	svc, store, conn, user, _ := actualTransferService(t, source.URL)
	defer svc.Close()
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, e := io.Copy(io.Discard, r.Body); e != nil {
			t.Error(e)
		}
		if _, e := store.Writer.Exec("UPDATE users SET disabled=1 WHERE id=?", user); e != nil {
			t.Error(e)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer dest.Close()
	_, uploaded, e := svc.ExportURL(context.Background(), conn, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT toUInt32(33620223)", Options: clickhouse.RawOptions{Format: "RowBinary"}}, aws.S3SignedURL{Method: "PUT", URL: dest.URL})
	if e == nil {
		t.Fatalf("revoked actor reported successful export after destination ACK: %+v", uploaded)
	}
	files, e := os.ReadDir(svc.spools.root)
	if e != nil || len(files) != 0 {
		t.Fatalf("spool cleanup files=%d err=%v", len(files), e)
	}
}

func TestExportRevocationCancelsIdleDestinationAcknowledgement(t *testing.T) {
	source := framedPeer(t, []byte{0xff, 0, 1, 2}, false)
	defer source.Close()
	svc, store, conn, user, _ := actualTransferService(t, source.URL)
	defer svc.Close()
	received, release := make(chan struct{}), make(chan struct{})
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(received)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer dest.Close()
	defer close(release)
	result := make(chan error, 1)
	go func() {
		_, _, e := svc.ExportURL(context.Background(), conn, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT toUInt32(33620223)", Options: clickhouse.RawOptions{Format: "RowBinary"}}, aws.S3SignedURL{Method: "PUT", URL: dest.URL})
		result <- e
	}()
	select {
	case <-received:
	case <-time.After(5 * time.Second):
		t.Fatal("destination not reached")
	}
	if _, e := store.Writer.Exec("UPDATE users SET disabled=1 WHERE id=?", user); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-result:
		if e == nil {
			t.Fatal("revocation reported success")
		}
	case <-time.After(3 * time.Second):
		t.Error("revoked export remains blocked waiting for destination acknowledgement")
	}
}

func TestBrowserStreamServiceVerifiesBeforeWriterAndBoundsReader(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(strconv.FormatBool(fail), func(t *testing.T) {
			peer := framedPeer(t, []byte{0xff, 0, 1, 2}, fail)
			defer peer.Close()
			s, _, conn, user, _ := actualTransferService(t, peer.URL)
			defer s.Close()
			var out strings.Builder
			result, e := s.ExportWriter(context.Background(), conn, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT toUInt32(33620223)", Options: clickhouse.RawOptions{Format: "RowBinary"}}, &out)
			if fail {
				if e == nil || out.Len() != 0 {
					t.Fatalf("unverified query emitted browser bytes: %x %v", out.String(), e)
				}
			} else if e != nil || out.String() != string([]byte{0xff, 0, 1, 2}) || result.Completion == "" {
				t.Fatalf("browser exact binary %x %+v %v", out.String(), result, e)
			}
		})
	}
	peer := framedPeer(t, nil, false)
	defer peer.Close()
	s, _, conn, user, _ := actualTransferService(t, peer.URL)
	defer s.Close()
	s.spools.maximum = 4
	_, e := s.ImportReader(context.Background(), conn, user, clickhouse.RawImportRequest{Database: "default", Table: "fixture", Options: clickhouse.RawOptions{Format: "RowBinary"}}, io.NopCloser(strings.NewReader("123456")), true)
	if e == nil {
		t.Fatal("browser reader bypassed configured artifact budget")
	}
}

func TestDatabaseCloseJoinsPublicationAfterNativeQuery(t *testing.T) {
	peer := framedPeer(t, []byte{0xff, 0, 1, 2}, false)
	defer peer.Close()
	s, _, conn, user, _ := actualTransferService(t, peer.URL)
	defer s.Close()
	arrived, release := make(chan struct{}), make(chan struct{})
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(arrived)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer dest.Close()
	defer close(release)
	result := make(chan error, 1)
	go func() {
		_, _, e := s.ExportURL(context.Background(), conn, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT toUInt32(33620223)", Options: clickhouse.RawOptions{Format: "RowBinary"}}, aws.S3SignedURL{Method: "PUT", URL: dest.URL})
		result <- e
	}()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("publication not reached")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if e := s.db.Close(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-result:
		if e == nil {
			t.Fatal("database close permitted successful outstanding publication")
		}
	case <-time.After(300 * time.Millisecond):
		t.Error("database Close returned with external publication still owned and active")
	}
	files, e := os.ReadDir(s.spools.root)
	if e != nil || len(files) != 0 {
		t.Errorf("database Close left owned spool files=%d error%v", len(files), e)
	}
}
