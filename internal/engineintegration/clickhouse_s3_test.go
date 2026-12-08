//go:build otto_clickhouse_interop

package engineintegration

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/clickhousetransfer"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/mongodb"
	"otto/internal/dbdrivers/mysql"
	"otto/internal/dbdrivers/postgres"
	"otto/internal/dbdrivers/redis"
	"otto/internal/dbviewer"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/pty"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sqlast"
	"otto/internal/state"
)

const s3InteropAccess = "AKIAIOSFODNN7EXAMPLE"
const s3InteropSecret = "owned-fixture-only-not-a-user-credential"
const s3InteropToken = "owned-fixture-session-token"

// This object peer validates incoming SigV4 independently of the production
// signer. It is not MinIO/AWS: no cloud compatibility, TLS or multipart claim.
// Its only side effects are memory and its owned allocated loopback listener.
type s3InteropPeer struct {
	mu                   sync.Mutex
	objects              map[string][]byte
	puts, gets, rejected int
}

func s3InteropEncode(text string) string {
	var out strings.Builder
	for _, b := range []byte(text) {
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("-_.~", rune(b)) {
			out.WriteByte(b)
		} else {
			fmt.Fprintf(&out, "%%%02X", b)
		}
	}
	return out.String()
}
func s3InteropMAC(key []byte, text string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(text))
	return h.Sum(nil)
}
func s3InteropSignature(r *http.Request) error {
	q := r.URL.Query()
	for _, name := range []string{"X-Amz-Algorithm", "X-Amz-Credential", "X-Amz-Date", "X-Amz-Expires", "X-Amz-SignedHeaders", "X-Amz-Security-Token", "X-Amz-Signature"} {
		if len(q[name]) != 1 {
			return errors.New("missing or duplicate signing field")
		}
	}
	if q.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" || q.Get("X-Amz-Security-Token") != s3InteropToken {
		return errors.New("algorithm/token")
	}
	credential := strings.Split(q.Get("X-Amz-Credential"), "/")
	if len(credential) != 5 || credential[0] != s3InteropAccess || credential[2] != "us-east-1" || credential[3] != "s3" || credential[4] != "aws4_request" {
		return errors.New("credential scope")
	}
	at, e := time.Parse("20060102T150405Z", q.Get("X-Amz-Date"))
	if e != nil || credential[1] != at.Format("20060102") {
		return errors.New("date scope")
	}
	expiry, e := strconv.Atoi(q.Get("X-Amz-Expires"))
	if e != nil || expiry < 1 || expiry > 600 || time.Now().Before(at.Add(-time.Minute)) || time.Now().After(at.Add(time.Duration(expiry)*time.Second)) {
		return errors.New("expired signing grant")
	}
	names := strings.Split(q.Get("X-Amz-SignedHeaders"), ";")
	if !sort.StringsAreSorted(names) {
		return errors.New("unsorted signed headers")
	}
	foundHost, foundLength := false, false
	var headers strings.Builder
	for i, name := range names {
		if name == "" || name != strings.ToLower(name) || i > 0 && name == names[i-1] {
			return errors.New("invalid signed headers")
		}
		value := r.Header.Get(name)
		if name == "host" {
			value = r.Host
			foundHost = true
		}
		if name == "content-length" {
			foundLength = true
			value = strconv.FormatInt(r.ContentLength, 10)
		}
		headers.WriteString(name + ":" + strings.Join(strings.Fields(value), " ") + "\n")
	}
	if !foundHost {
		return errors.New("host not bound")
	}
	if r.Method == "PUT" && (!foundLength || r.ContentLength < 0) {
		return errors.New("PUT content length not bound")
	}
	supplied, e := hex.DecodeString(q.Get("X-Amz-Signature"))
	if e != nil || len(supplied) != 32 {
		return errors.New("invalid signature bytes")
	}
	q.Del("X-Amz-Signature")
	pairs := []string{}
	for key, values := range q {
		for _, value := range values {
			pairs = append(pairs, s3InteropEncode(key)+"="+s3InteropEncode(value))
		}
	}
	sort.Strings(pairs)
	canonical := r.Method + "\n" + r.URL.EscapedPath() + "\n" + strings.Join(pairs, "&") + "\n" + headers.String() + "\n" + strings.Join(names, ";") + "\nUNSIGNED-PAYLOAD"
	digest := sha256.Sum256([]byte(canonical))
	scope := strings.Join(credential[1:], "/")
	signing := s3InteropMAC([]byte("AWS4"+s3InteropSecret), credential[1])
	for _, part := range credential[2:] {
		signing = s3InteropMAC(signing, part)
	}
	expected := s3InteropMAC(signing, "AWS4-HMAC-SHA256\n"+q.Get("X-Amz-Date")+"\n"+scope+"\n"+hex.EncodeToString(digest[:]))
	if !hmac.Equal(expected, supplied) {
		return errors.New("signature mismatch")
	}
	return nil
}
func (p *s3InteropPeer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if e := s3InteropSignature(r); e != nil {
		p.mu.Lock()
		p.rejected++
		p.mu.Unlock()
		http.Error(w, "SignatureDoesNotMatch", 403)
		return
	}
	key := r.URL.EscapedPath()
	if !strings.HasPrefix(key, "/owned-bucket/") {
		http.Error(w, "NoSuchBucket", 404)
		return
	}
	switch r.Method {
	case "PUT":
		raw, e := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
		if e != nil || len(raw) > 1<<20 || r.ContentLength != int64(len(raw)) {
			http.Error(w, "InvalidBody", 400)
			return
		}
		p.mu.Lock()
		p.objects[key] = append([]byte(nil), raw...)
		p.puts++
		p.mu.Unlock()
		w.Header().Set("ETag", `"owned-signed-object"`)
		w.WriteHeader(200)
	case "GET":
		p.mu.Lock()
		raw, ok := p.objects[key]
		raw = append([]byte(nil), raw...)
		p.gets++
		p.mu.Unlock()
		if !ok {
			http.Error(w, "NoSuchKey", 404)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		w.Write(raw)
	default:
		http.Error(w, "MethodNotAllowed", 405)
	}
}

// TestClickHouseBulkS3PresignInterop is selected by the existing opt-in
// --include-bulk gate and requires its owned real-server harness identity.
func TestClickHouseBulkS3PresignInterop(t *testing.T) {
	runS3PresignInterop(t, false)
}

// The existing HTTP and new native paths run the exact same original oracle.
// A selected native client is never replaced with HTTP on failure.
func runS3PresignInterop(t *testing.T, native bool) {
	f := newInterop(t)
	// Both selected gates share one owned server; isolate only the new native
	// tables in a nonce-derived database rather than deleting the HTTP fixture.
	if native {
		f.owner.Database += "_native_s3"
		f.post(t, "CREATE DATABASE `"+f.owner.Database+"`", nil)
	}
	ownership, e := os.ReadFile(filepath.Join(required(t, "OTTO_CH_INTEROP_ROOT"), "ownership.json"))
	if e != nil {
		t.Fatal(e)
	}
	var selected struct {
		Path string `json:"server_binary"`
		SHA  string `json:"server_sha256"`
	}
	if e = json.Unmarshal(ownership, &selected); e != nil {
		t.Fatal(e)
	}
	const expectedBinary = "/Users/otto-dev/Library/Application Support/Otto/bin/clickhouse"
	const expectedSHA = "9e7ab3892e042a75a7cf21acedb943a69c34bd8eebd1faf314b764fcc68f7019"
	if selected.Path != expectedBinary || selected.SHA != expectedSHA {
		t.Fatal("selected root-approved source ClickHouse artifact identity missing")
	}
	binary, e := os.Open(selected.Path)
	if e != nil {
		t.Fatal(e)
	}
	digest := sha256.New()
	_, readErr := io.Copy(digest, binary)
	closeErr := binary.Close()
	if readErr != nil || closeErr != nil || hex.EncodeToString(digest.Sum(nil)) != expectedSHA {
		t.Fatal("selected root-approved source artifact changed")
	}
	peerState := &s3InteropPeer{objects: map[string][]byte{}}
	peer := httptest.NewServer(peerState)
	t.Cleanup(peer.Close)
	svc, owner, denied, account, connection := newS3InteropService(t, f, peer.URL, native)
	ctx := auth.WithRequestCredential(context.Background(), auth.RequestCredential{})
	amounts := []string{"0.000000", "0.000001", "-0.000001", "999999999999.999999", "-999999999999.999999", "1.230000"}
	for _, format := range []string{"CSVWithNames", "JSONEachRow"} {
		t.Run(format, func(t *testing.T) {
			stem := strings.ToLower(format)
			source, target := "s3_"+stem+"_source", "s3_"+stem+"_target"
			schema := " (n UInt32,amount Decimal(18,6),nullable Nullable(Decimal(18,6)),note String) ENGINE=Memory"
			for _, table := range []string{source, target} {
				f.post(t, "CREATE TABLE "+tableName(f.owner.Database, table)+schema, nil)
			}
			var input bytes.Buffer
			if format == "CSVWithNames" {
				writer := csv.NewWriter(&input)
				if e := writer.Write([]string{"n", "amount", "nullable", "note"}); e != nil {
					t.Fatal(e)
				}
				for i, amount := range amounts {
					nullable := amount
					if i%2 == 0 {
						nullable = `\N`
					}
					if e := writer.Write([]string{strconv.Itoa(i + 1), amount, nullable, "line,β\n" + strconv.Itoa(i)}); e != nil {
						t.Fatal(e)
					}
				}
				writer.Flush()
				if e := writer.Error(); e != nil {
					t.Fatal(e)
				}
			} else {
				enc := json.NewEncoder(&input)
				for i, amount := range amounts {
					var nullable any = amount
					if i%2 == 0 {
						nullable = nil
					}
					if e := enc.Encode(map[string]any{"n": i + 1, "amount": amount, "nullable": nullable, "note": "line,β\n" + strconv.Itoa(i)}); e != nil {
						t.Fatal(e)
					}
				}
			}
			options := clickhouse.RawOptions{Format: format, Settings: map[string]string{"output_format_json_quote_decimals": "1"}}
			imported, e := svc.ImportReader(ctx, connection, owner, clickhouse.RawImportRequest{Database: f.owner.Database, Table: source, Options: options}, io.NopCloser(bytes.NewReader(input.Bytes())), true)
			if e != nil || imported.Completion == "" {
				t.Fatalf("real %s initial import: %+v %v", format, imported, e)
			}
			assertS3InteropRows(t, f, source, amounts)
			object := clickhousetransfer.S3Object{AccountID: account, Bucket: "owned-bucket", Key: "literal%2F/β " + format + ".data", PathStyle: true, ExpiresIn: 300}
			export := clickhouse.RawExportRequest{Database: f.owner.Database, Statement: "SELECT n,amount,nullable,note FROM " + tableName(f.owner.Database, source) + " ORDER BY n", Options: options}
			exported, uploaded, e := svc.ExportS3(ctx, connection, owner, export, clickhousetransfer.S3Destination{S3Object: object, Mode: clickhousetransfer.S3PresignedPUT, Overwrite: true})
			if e != nil || exported.Completion == "" || uploaded.Mode != clickhousetransfer.S3PresignedPUT || uploaded.Bytes == 0 || exported.Bytes == nil || *exported.Bytes != uploaded.Bytes {
				t.Fatalf("real %s presigned export: %+v %+v %v", format, exported, uploaded, e)
			}
			peerState.mu.Lock()
			putsBefore, getsBefore := peerState.puts, peerState.gets
			peerState.mu.Unlock()
			if _, e = svc.ImportS3(ctx, connection, denied, clickhouse.RawImportRequest{Database: f.owner.Database, Table: target, Options: options}, object, true); e == nil {
				t.Fatal("ungranted user imported object")
			}
			peerState.mu.Lock()
			noDeniedRead := peerState.puts == putsBefore && peerState.gets == getsBefore
			peerState.mu.Unlock()
			if !noDeniedRead {
				t.Fatal("authorization denial still touched object")
			}
			imported, e = svc.ImportS3Source(ctx, connection, owner, clickhouse.RawImportRequest{Database: f.owner.Database, Table: target, Options: options}, clickhousetransfer.S3Source{S3Object: object, Mode: clickhousetransfer.S3PresignedGET, MaxBytes: 1 << 20}, true)
			if e != nil || imported.Completion == "" || imported.Bytes == nil || *imported.Bytes != uploaded.Bytes {
				t.Fatalf("real %s presigned reimport: %+v %v", format, imported, e)
			}
			assertS3InteropRows(t, f, target, amounts)
			signed, e := svc.PresignURL(ctx, owner, account, aws.S3PresignOptions{Method: "GET", Bucket: object.Bucket, Key: object.Key, PathStyle: true, ExpiresIn: 300})
			if e != nil {
				t.Fatal(e)
			}
			for _, mutation := range []string{"signature", "method", "path", "token"} {
				bad, e := http.NewRequest("GET", signed.URL, nil)
				if e != nil {
					t.Fatal(e)
				}
				switch mutation {
				case "signature":
					q := bad.URL.Query()
					q.Set("X-Amz-Signature", strings.Repeat("0", 64))
					bad.URL.RawQuery = q.Encode()
				case "method":
					bad.Method = "PUT"
				case "path":
					bad.URL.Path += "-tampered"
					bad.URL.RawPath = ""
				case "token":
					q := bad.URL.Query()
					q.Set("X-Amz-Security-Token", "not-the-authorized-token")
					bad.URL.RawQuery = q.Encode()
				}
				response, e := f.client.Do(bad)
				if e != nil {
					t.Fatal(e)
				}
				_, readErr := io.Copy(io.Discard, response.Body)
				closeErr := response.Body.Close()
				if readErr != nil || closeErr != nil || response.StatusCode != 403 {
					t.Fatal("tampered signature accepted", mutation, response.StatusCode, readErr, closeErr)
				}
			}
			// A valid account-backed PUT grant binds three bytes; send four.
			// NewRequest emits the actual Content-Length, so this reaches the
			// peer and must fail signature validation before replacing data.
			lengthGrant, e := svc.PresignURL(ctx, owner, account, aws.S3PresignOptions{Method: "PUT", Bucket: object.Bucket, Key: object.Key, PathStyle: true, ExpiresIn: 300, Headers: map[string]string{"content-length": "3"}})
			if e != nil {
				t.Fatal(e)
			}
			badLength, e := http.NewRequest("PUT", lengthGrant.URL, strings.NewReader("four"))
			if e != nil {
				t.Fatal(e)
			}
			lengthResponse, e := f.client.Do(badLength)
			if e != nil {
				t.Fatal(e)
			}
			_, lengthReadErr := io.Copy(io.Discard, lengthResponse.Body)
			lengthCloseErr := lengthResponse.Body.Close()
			if lengthReadErr != nil || lengthCloseErr != nil || lengthResponse.StatusCode != 403 {
				t.Fatal("tampered signed length accepted", lengthResponse.StatusCode, lengthReadErr, lengthCloseErr)
			}

		})
	}
	peerState.mu.Lock()
	defer peerState.mu.Unlock()
	if peerState.puts != 2 || peerState.gets != 2 || peerState.rejected != 10 || len(peerState.objects) != 2 {
		t.Fatalf("object operation accounting puts=%d gets=%d rejected=%d objects=%d", peerState.puts, peerState.gets, peerState.rejected, len(peerState.objects))
	}
	// These independent wire-key goldens prevent a mutually consistent but
	// incorrect double-encoding in exporter/importer from passing a roundtrip.
	for _, key := range []string{"/owned-bucket/literal%252F/%CE%B2%20CSVWithNames.data", "/owned-bucket/literal%252F/%CE%B2%20JSONEachRow.data"} {
		if _, ok := peerState.objects[key]; !ok {
			t.Fatalf("exact escaped S3 object key absent: %q", key)
		}
	}

	t.Log("real ClickHouse CSV/JSON Decimal18,6 bounds/null/schema -> actual account-backed signer PUT -> independent signature validation -> signed GET -> actual ClickHouse exact reimport")
}
func assertS3InteropRows(t *testing.T, f *interopFixture, table string, amounts []string) {
	t.Helper()
	var expected strings.Builder
	for i, amount := range amounts {
		nullable, flag := serverDecimalValue(amount).(string), "0"
		if i%2 == 0 {
			nullable, flag = "NULL", "1"
		}
		fmt.Fprintf(&expected, "%d\t%s\t%s\t%s\t%s\n", i+1, serverDecimalValue(amount), flag, nullable, strings.ToUpper(hex.EncodeToString([]byte("line,β\n"+strconv.Itoa(i)))))
	}
	actual := f.post(t, "SELECT n,toString(amount),isNull(nullable),ifNull(toString(nullable),'NULL'),hex(note) FROM "+tableName(f.owner.Database, table)+" ORDER BY n FORMAT TabSeparatedRaw", nil)
	if string(actual) != expected.String() {
		t.Fatalf("independent Decimal/null/bytes oracle table%s got%q want%q", table, actual, expected.String())
	}
	schema := f.post(t, "SELECT name,type FROM system.columns WHERE database='"+f.owner.Database+"' AND table='"+table+"' ORDER BY position FORMAT TabSeparatedRaw", nil)
	if strings.ReplaceAll(string(schema), " ", "") != "n\tUInt32\namount\tDecimal(18,6)\nnullable\tNullable(Decimal(18,6))\nnote\tString\n" {
		t.Fatalf("exact physical schema changed: %q", schema)
	}
}

func newS3InteropService(t *testing.T, f *interopFixture, endpoint string, native ...bool) (*clickhousetransfer.Service, string, string, string, string) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	store, e := state.Open(ctx, filepath.Join(home, "state.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := store.Close(); e != nil {
			t.Error(e)
		}
	})
	owner, e := identity.New(store).Create(ctx, "s3-owner", "fixture-only-hash", "owner", true)
	if e != nil {
		t.Fatal(e)
	}
	denied, e := identity.New(store).Create(ctx, "s3-denied", "fixture-only-hash", "denied", false)
	if e != nil {
		t.Fatal(e)
	}
	parser, e := sqlast.NewClient(sqlast.ClientOptions{Executable: f.owner.SQLWorker, RequestTimeout: 15 * time.Second, IdleTimeout: time.Second, QueueCapacity: 4})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := parser.Close(); e != nil {
			t.Error(e)
		}
	})
	var ch *clickhouse.Driver
	transportMode, port := "http", f.owner.HTTPPort
	if len(native) > 0 && native[0] {
		ch, e = nativeS3InteropDriver(t, parser)
		transportMode, port = "native", f.owner.NativePort
	} else {
		ch, e = clickhouse.New(parser)
	}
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
	secretStore := secrets.NewFileStore(filepath.Join(home, "secrets"))
	db, e := dbviewer.New(store, dbviewer.Options{Registry: registry, Secrets: secretStore, Parser: parser})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := db.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	params, _ := json.Marshal(map[string]any{"host": "127.0.0.1", "port": port, "transport": transportMode, "user": "default", "database": f.owner.Database})
	connection, e := connectionsrepo.New(store).Create(ctx, connectionsrepo.NewConnection{Name: "owned real CH S3 transfer", Kind: connectionsrepo.Clickhouse, Params: params, CreatedBy: owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(16)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	ref := "owned-s3-fixture-secret"
	value, _ := json.Marshal(map[string]string{"secret_access_key": s3InteropSecret, "session_token": s3InteropToken})
	if e := secretStore.Put(ref, string(value)); e != nil {
		t.Fatal(e)
	}
	awsService, e := aws.NewService(aws.Options{Home: home, DataDir: filepath.Join(home, "data"), Store: store, Secrets: secretStore, Events: bus, Binary: func() (string, error) { return "", errors.New("S3 interop must not execute AWS CLI") }, Runner: aws.NewRunner([]string{"HOME=" + home, "PATH="}), SpawnCommand: func(context.Context, string, string, string, pty.CommandSpec, string, json.RawMessage) (sessionmodel.Session, error) {
		return sessionmodel.Session{}, errors.New("S3 interop must not spawn sessions")
	}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(awsService.Close)
	accountParams, _ := json.Marshal(map[string]any{"access_key_id": s3InteropAccess, "endpoint_url": endpoint})
	account, e := awsService.Repo.Create(ctx, aws.NewAccount{Name: "owned SigV4 object peer", AuthMode: "access_keys", Region: "us-east-1", Params: accountParams, SecretRef: &ref, Environment: connectionsrepo.Dev, CreatedBy: &owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	urls, e := clickhousetransfer.NewURLTransport(&http.Client{Transport: transport, Timeout: 20 * time.Second})
	transport.CloseIdleConnections()
	if e != nil {
		t.Fatal(e)
	}
	spools, e := clickhousetransfer.NewSpooler(filepath.Join(home, "spools"), 1<<20)
	if e != nil {
		t.Fatal(e)
	}
	svc, e := clickhousetransfer.New(clickhousetransfer.Options{Database: db, AWS: awsService, Store: store, URLs: urls, AccountURLs: urls, Spools: spools})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := svc.Close(); e != nil {
			t.Error(e)
		}
	})
	return svc, owner.ID, denied.ID, account.ID, connection.ID
}
