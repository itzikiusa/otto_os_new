package tlsroots

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"otto/internal/dbdrivers/testwire"
	"testing"
)

func TestMozillaPoolCallsKeepTrustMutationsAndExplicitCAsIndependent(t *testing.T) {
	pairA, _ := testwire.Certificate(t, "root-a.fixture")
	pairB, _ := testwire.Certificate(t, "root-b.fixture")
	certA, err := x509.ParseCertificate(pairA.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	certB, err := x509.ParseCertificate(pairB.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	encode := func(cert *x509.Certificate) []byte {
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	}
	plain, err := Pool(nil)
	if err != nil {
		t.Fatal(err)
	}
	withA, err := Pool(encode(certA))
	if err != nil {
		t.Fatal(err)
	}
	withB, err := Pool(encode(certB))
	if err != nil {
		t.Fatal(err)
	}
	verify := func(label string, pool *x509.CertPool, cert *x509.Certificate, trusted bool) {
		t.Helper()
		_, err := cert.Verify(x509.VerifyOptions{Roots: pool, DNSName: cert.DNSNames[0], KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
		if (err == nil) != trusted {
			t.Fatalf("%s trust=%v want=%v err=%v", label, err == nil, trusted, err)
		}
	}
	verify("explicit A positive", withA, certA, true)
	verify("explicit B positive", withB, certB, true)
	verify("A must not inherit B", withA, certB, false)
	verify("B must not inherit A", withB, certA, false)
	verify("plain must not inherit explicit A", plain, certA, false)
	plain.AddCert(certB)
	verify("caller mutation positive", plain, certB, true)
	verify("A must not inherit caller mutation", withA, certB, false)
	later, err := Pool(nil)
	if err != nil {
		t.Fatal(err)
	}
	verify("future call must not inherit caller mutation", later, certB, false)
	verify("future call must not inherit explicit A", later, certA, false)
	if _, err := Pool([]byte("-----BEGIN CERTIFICATE-----\nAQID\n-----END CERTIFICATE-----\n")); err == nil {
		t.Fatal("warm frozen roots bypassed per-call explicit CA DER validation")
	}
}

func TestMozillaPoolConcurrentCallerMutationDoesNotLeakTrust(t *testing.T) {
	pair, _ := testwire.Certificate(t, "parallel-root.fixture")
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 8)
	for i := 0; i < cap(results); i++ {
		go func(add bool) {
			pool, err := Pool(nil)
			if err != nil {
				results <- err
				return
			}
			if add {
				pool.AddCert(cert)
			}
			_, err = cert.Verify(x509.VerifyOptions{Roots: pool, DNSName: "parallel-root.fixture", KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
			if (err == nil) != add {
				results <- fmt.Errorf("concurrent private trust=%v want=%v: %v", err == nil, add, err)
				return
			}
			results <- nil
		}(i%2 == 0)
	}
	for i := 0; i < cap(results); i++ {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
}

// A root-owned -benchtime=3x run compares identical inputs before/after. The
// fixture certificate is constructed before timing; all old tests still run.
func BenchmarkMozillaPoolConstruction(b *testing.B) {
	pair, _ := testwire.Certificate(b, "benchmark-root.fixture")
	extra := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})
	for _, tc := range []struct {
		name  string
		extra []byte
		count int
	}{{"mozilla_only", nil, 118}, {"mozilla_plus_explicit", extra, 119}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				pool, err := Pool(tc.extra)
				if err != nil || len(pool.Subjects()) != tc.count {
					b.Fatalf("roots=%v err=%v", pool, err)
				}
			}
		})
	}
}
