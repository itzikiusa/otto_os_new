package mongodb

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"go.mongodb.org/mongo-driver/v2/bson"
	"golang.org/x/crypto/pbkdf2"
	"io"
	"net"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/testwire"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMongoNativeTLSVerifiesCertificateAndHostname(t *testing.T) {
	for _, tt := range []struct {
		name                   string
		verify, hostnameOK, ok bool
	}{{"verified", true, true, true}, {"wrong-host", true, false, false}, {"explicit-insecure", false, false, true}} {
		t.Run(tt.name, func(t *testing.T) {
			host := "fixture.invalid"
			if tt.hostnameOK {
				host = "127.0.0.1"
			}
			cert, _ := testwire.Certificate(t, host)
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			f := startMongoWireListener(t, tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}), false)
			ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}))
			d := New()
			cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: f.port, TLS: dbconfig.TLSConfig{Mode: dbconfig.Required, Verify: tt.verify, CACert: &ca}, Params: map[string]json.RawMessage{"conn_string": nil}})
			defer d.Close(context.Background(), cfg.CacheKey())
			ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
			defer cancel()
			result, err := d.Test(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if result.OK != tt.ok {
				t.Fatalf("TLS outcome %v want %v", result.OK, tt.ok)
			}
		})
	}
}
func TestSOCKSRetainsEveryReplicaAddressWithoutLocalDNS(t *testing.T) {
	seen := make(chan string, 2)
	server := testwire.Listen(t, func(conn net.Conn) {
		var greeting [2]byte
		if _, err := io.ReadFull(conn, greeting[:]); err != nil {
			return
		}
		methods := make([]byte, int(greeting[1]))
		if _, err := io.ReadFull(conn, methods); err != nil {
			return
		}
		if _, err := conn.Write([]byte{5, 0}); err != nil {
			return
		}
		var head [4]byte
		if _, err := io.ReadFull(conn, head[:]); err != nil {
			return
		}
		if head[0] != 5 || head[1] != 1 || head[3] != 3 {
			t.Error("replica host resolved or unsupported SOCKS shape")
			return
		}
		var size [1]byte
		if _, err := io.ReadFull(conn, size[:]); err != nil {
			return
		}
		name := make([]byte, int(size[0])+2)
		if _, err := io.ReadFull(conn, name); err != nil {
			return
		}
		seen <- fmt.Sprintf("%s:%d", name[:len(name)-2], binary.BigEndian.Uint16(name[len(name)-2:]))
		_, _ = conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 1})
		_, _ = io.Copy(io.Discard, conn)
	})
	cfg := dbconfig.ResolvedConfig{Host: "ignored.invalid", Port: 27017, Params: map[string]json.RawMessage{"__socks_port": json.RawMessage(fmt.Sprint(server.Port()))}}
	opts, err := clientOptions(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, target := range []string{"replica-one.invalid:27017", "replica-two.invalid:27018"} {
		conn, err := opts.Dialer.DialContext(ctx, "tcp", target)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		select {
		case actual := <-seen:
			if actual != target {
				t.Fatal(actual, target)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
func TestNativeProbeAuthenticatesSCRAMSHA256BeforeCatalog(t *testing.T) {
	f := startMongoWire(t, false)
	var mu sync.Mutex
	type conversation struct{ first, server string }
	conversations := map[string]conversation{}
	authenticated := false
	mac := func(key []byte, message string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(message))
		return h.Sum(nil)
	}
	attributes := func(payload string) map[string]string {
		fields := map[string]string{}
		for _, item := range strings.Split(payload, ",") {
			key, value, _ := strings.Cut(item, "=")
			fields[key] = value
		}
		return fields
	}
	f.mu.Lock()
	f.reply = func(command bson.D) bson.D {
		mu.Lock()
		defer mu.Unlock()
		switch command[0].Key {
		case "saslStart":
			raw, _ := docValue(command, "mechanism")
			if raw != "SCRAM-SHA-256" {
				t.Error(raw)
			}
			raw, _ = docValue(command, "payload")
			payload := string(raw.(bson.Binary).Data)
			if !strings.HasPrefix(payload, "n,,") {
				t.Error(payload)
			}
			first := strings.TrimPrefix(payload, "n,,")
			fields := attributes(first)
			nonce := fields["r"] + "fixture-server-nonce"
			server := "r=" + nonce + ",s=" + base64.StdEncoding.EncodeToString([]byte("fixture-salt")) + ",i=4096"
			conversations[nonce] = conversation{first, server}
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "conversationId", Value: int32(1)}, {Key: "done", Value: false}, {Key: "payload", Value: bson.Binary{Data: []byte(server)}}}
		case "saslContinue":
			raw, _ := docValue(command, "payload")
			final := string(raw.(bson.Binary).Data)
			fields := attributes(final)
			conv, ok := conversations[fields["r"]]
			if !ok {
				t.Error("unknown nonce")
			}
			withoutProof, _, _ := strings.Cut(final, ",p=")
			message := conv.first + "," + conv.server + "," + withoutProof
			salted := pbkdf2.Key([]byte("fixture-password"), []byte("fixture-salt"), 4096, 32, sha256.New)
			key := mac(salted, "Client Key")
			stored := sha256.Sum256(key)
			signature := mac(stored[:], message)
			for i := range key {
				key[i] ^= signature[i]
			}
			if base64.StdEncoding.EncodeToString(key) != fields["p"] {
				t.Error("native client SCRAM password proof mismatch")
			}
			serverSignature := mac(mac(salted, "Server Key"), message)
			authenticated = true
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "conversationId", Value: int32(1)}, {Key: "done", Value: true}, {Key: "payload", Value: bson.Binary{Data: []byte("v=" + base64.StdEncoding.EncodeToString(serverSignature))}}}
		case "listDatabases":
			if !authenticated {
				t.Error("catalog before authentication")
			}
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "databases", Value: bson.A{bson.D{{Key: "name", Value: "fixture"}}}}}
		case "buildInfo":
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "version", Value: "8.auth-fixture"}}
		default:
			return bson.D{{Key: "ok", Value: 1.0}}
		}
	}
	f.mu.Unlock()
	d := New()
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: f.port, User: stringPtr("fixture-user"), Password: stringPtr("fixture-password"), Params: map[string]json.RawMessage{"conn_string": json.RawMessage(fmt.Sprintf(`"mongodb://fixture-user:fixture-password@127.0.0.1:%d/?authMechanism=SCRAM-SHA-256"`, f.port))}})
	defer d.Close(context.Background(), cfg.CacheKey())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	result, err := d.Test(ctx, cfg)
	if err != nil || !result.OK {
		t.Fatal(result, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !authenticated {
		t.Fatal("native auth never completed")
	}
}
