package brokers

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"github.com/twmb/franz-go/pkg/kmsg"
	"hash"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func kafkaTLSFixture(t *testing.T, matching bool) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, DNSNames: []string{"fixture.invalid"}}
	if matching {
		template.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	}
	der, e := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	cert, e := x509.ParseCertificate(der)
	if e != nil {
		t.Fatal(e)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}
func TestKafkaPrivateTLSVerificationAndSkip(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		matching, trust, skip, ok bool
	}{{"trusted", true, true, false, true}, {"unknown", true, false, false, false}, {"wrong-host", false, true, false, false}, {"skip", false, false, true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			cert, roots := kafkaTLSFixture(t, tc.matching)
			raw, e := net.Listen("tcp4", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
			}
			p := newKafkaProtocolPeerListener(t, tls.NewListener(raw, &tls.Config{Certificates: []tls.Certificate{cert}}), nil)
			cfg := &tls.Config{}
			if tc.trust {
				cfg.RootCAs = roots
			}
			c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: p.Address(), SecurityProtocol: SSL, TLSSkipVerify: tc.skip}, KafkaClientOptions{TLSConfig: cfg})
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
			defer cancel()
			_, e = c.Test(ctx)
			if (e == nil) != tc.ok {
				t.Fatalf("TLS success %v expected %v", e == nil, tc.ok)
			}
		})
	}
}

func kafkaSCRAMAttrs(s string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		if len(part) >= 2 && part[1] == '=' {
			out[part[:1]] = part[2:]
		}
	}
	return out
}
func kafkaHMAC(h func() hash.Hash, key []byte, text string) []byte {
	m := hmac.New(h, key)
	m.Write([]byte(text))
	return m.Sum(nil)
}
func TestKafkaPrivateSASLPlainAndSCRAM(t *testing.T) {
	for _, mechanism := range []SASLMechanism{Plain, ScramSHA256, ScramSHA512} {
		t.Run(string(mechanism), func(t *testing.T) {
			user, password := "fixture-user", "fixture-password"
			var mu sync.Mutex
			first := map[string]string{}
			var peer *kafkaProtocolPeer
			peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
				switch r := req.(type) {
				case *kmsg.MetadataRequest:
					return peer.metadata(), nil
				case *kmsg.SASLHandshakeRequest:
					if r.Mechanism != mechanism.Librdkafka() {
						return nil, fmt.Errorf("SASL mechanism differs")
					}
					return kmsg.NewPtrSASLHandshakeResponse(), nil
				case *kmsg.SASLAuthenticateRequest:
					out := kmsg.NewPtrSASLAuthenticateResponse()
					if mechanism == Plain {
						if !bytes.Equal(r.SASLAuthBytes, []byte("\x00"+user+"\x00"+password)) {
							return nil, fmt.Errorf("PLAIN credential bytes differ")
						}
						return out, nil
					}
					msg := string(r.SASLAuthBytes)
					salt := []byte("private-fixture-salt")
					if strings.HasPrefix(msg, "n,,") {
						bare := strings.TrimPrefix(msg, "n,,")
						attrs := kafkaSCRAMAttrs(bare)
						if attrs["n"] != user || attrs["r"] == "" {
							return nil, fmt.Errorf("SCRAM first message differs")
						}
						nonce := attrs["r"] + "fixture"
						mu.Lock()
						first[nonce] = bare
						mu.Unlock()
						out.SASLAuthBytes = []byte("r=" + nonce + ",s=" + base64.StdEncoding.EncodeToString(salt) + ",i=4096")
						return out, nil
					}
					attrs := kafkaSCRAMAttrs(msg)
					mu.Lock()
					bare, ok := first[attrs["r"]]
					delete(first, attrs["r"])
					mu.Unlock()
					if !ok || attrs["c"] != "biws" {
						return nil, fmt.Errorf("SCRAM final message differs")
					}
					h := sha256.New
					if mechanism == ScramSHA512 {
						h = sha512.New
					}
					salted, e := pbkdf2.Key(h, password, salt, 4096, h().Size())
					if e != nil {
						return nil, e
					}
					clientKey := kafkaHMAC(h, salted, "Client Key")
					digest := h()
					digest.Write(clientKey)
					stored := digest.Sum(nil)
					serverFirst := "r=" + attrs["r"] + ",s=" + base64.StdEncoding.EncodeToString(salt) + ",i=4096"
					without, _, ok := strings.Cut(msg, ",p=")
					if !ok {
						return nil, fmt.Errorf("missing SCRAM proof")
					}
					auth := bare + "," + serverFirst + "," + without
					proof, e := base64.StdEncoding.DecodeString(attrs["p"])
					if e != nil {
						return nil, e
					}
					signature := kafkaHMAC(h, stored, auth)
					if len(proof) != len(signature) {
						return nil, fmt.Errorf("invalid SCRAM proof size")
					}
					for i := range proof {
						proof[i] ^= signature[i]
					}
					if !hmac.Equal(proof, clientKey) {
						return nil, fmt.Errorf("invalid SCRAM proof")
					}
					serverKey := kafkaHMAC(h, salted, "Server Key")
					out.SASLAuthBytes = []byte("v=" + base64.StdEncoding.EncodeToString(kafkaHMAC(h, serverKey, auth)))
					return out, nil
				}
				return nil, fmt.Errorf("unexpected SASL fixture API %d", req.Key())
			})
			c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address(), SecurityProtocol: SASLPlaintext, SASLMechanism: &mechanism, SASLUsername: &user, SASLPassword: &password}, KafkaClientOptions{})
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if _, e = c.Test(ctx); e != nil {
				t.Fatal(e)
			}
			if peer.count(17) == 0 || peer.count(36) == 0 {
				t.Fatal("authentication was bypassed")
			}
		})
	}
}
