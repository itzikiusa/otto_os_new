package tlsroots

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"otto/internal/dbdrivers/testwire"
	"strings"
	"testing"
	"time"
)

func TestFrozenLatestMozillaAnchorsRetainGeneratedConstraint(t *testing.T) {
	certs, e := mozillaCertificates()
	if e != nil {
		t.Fatal(e)
	}
	if len(certs) != 118 {
		t.Fatalf("latest frozen root count=%d", len(certs))
	}
	seen := false
	for _, c := range certs {
		sum := sha256.Sum256(c.Raw)
		id := hex.EncodeToString(sum[:])
		switch id {
		case "46edc3689046d53a453fb3104ab80dcaec658b2660ea1629dd7e867990648716":
			seen = true
			if len(c.PermittedDNSDomains) != 1 || c.PermittedDNSDomains[0] != ".tr" || !c.PermittedDNSDomainsCritical {
				t.Fatal("Mozilla trust-anchor constraint lost")
			}
		case "125609aa301da0a249b97a8239cb6a34216f44dcac9f3954b14292f2e8c8608f", "bc4d809b15189d78db3e1d8cf4f9726a795da1643ca5f1358e1ddb0edc0d7eb3":
			t.Fatal("latest removed root retained")
		}
	}
	if !seen {
		t.Fatal("constrained root absent")
	}
	p, e := Pool(nil)
	if e != nil || len(p.Subjects()) != 118 {
		t.Fatal(e)
	}
}
func TestChainVerifierPreservesChainButOmitsIdentity(t *testing.T) {
	cert, roots := testwire.Certificate(t, "wrong.fixture")
	leaf, e := x509.ParseCertificate(cert.Certificate[0])
	if e != nil {
		t.Fatal(e)
	}
	verify := ChainVerifier(roots)
	state := tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}, ServerName: "expected.fixture"}
	if e = verify(state); e != nil {
		t.Fatal("source chain-only exception incorrectly verifies hostname", e)
	}
	if _, e = leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "expected.fixture"}); e == nil {
		t.Fatal("fixture must fail ordinary hostname verification")
	}
	empty := x509.NewCertPool()
	if e = ChainVerifier(empty)(state); e == nil {
		t.Fatal("chain-only bypass accepted untrusted root")
	}
	if e = verify(tls.ConnectionState{}); e == nil {
		t.Fatal("no peer accepted")
	}
}
func TestExplicitCARejectsMalformedAndDoesNotConsultSystemStore(t *testing.T) {
	// sqlx-core0.9 CertificateDer::pem_slice_iter yields zero items for
	// non-PEM text, so its verified root store remains Mozilla-only.
	if p, e := Pool([]byte("not PEM")); e != nil || len(p.Subjects()) != 118 {
		t.Fatal("SQLx zero-cert iterator semantics", e)
	}
	if _, e := ParseCertificates([]byte("not PEM")); e == nil {
		t.Fatal("strict engine parser must reject non-PEM")
	}

	_, e := Pool([]byte("-----BEGIN CERTIFICATE-----\ninvalid\n-----END CERTIFICATE-----"))
	if e == nil {
		t.Fatal("malformed certificate accepted")
	}
	if e != nil && strings.Contains(e.Error(), "invalid\n") {
		t.Fatal("CA contents leaked")
	}
}

func TestAdditionalCAAndMixedMalformedDER(t *testing.T) {
	cert, _ := testwire.Certificate(t, "fixture.test")
	extra := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})
	pool, e := Pool(extra)
	if e != nil || len(pool.Subjects()) != 119 {
		t.Fatal("explicit CA must supplement Mozilla roots", e)
	}
	if _, e = ParseCertificates(append(extra, []byte("-----BEGIN CERTIFICATE-----\nAQID\n-----END CERTIFICATE-----\n")...)); e == nil {
		t.Fatal("mixed valid+malformed CA bundle accepted")
	}
}

func TestParsedRootDNSConstraintIsEnforcedDuringChainOnlyVerification(t *testing.T) {
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "private constrained root"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	caDER, e := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	root, e := x509.ParseCertificate(caDER)
	if e != nil {
		t.Fatal(e)
	}
	// This mirrors Mozilla's independently imposed trust-anchor fields. The
	// preceding frozen-bundle test proves those fields are set on the real root.
	applyTUBITAKConstraint(root)
	roots := x509.NewCertPool()
	roots.AddCert(root)
	for i, name := range []string{"db.fixture.tr", "db.fixture.test"} {
		leaf := &x509.Certificate{SerialNumber: big.NewInt(int64(i + 2)), DNSNames: []string{name}, NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		der, e := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, key)
		if e != nil {
			t.Fatal(e)
		}
		parsed, e := x509.ParseCertificate(der)
		if e != nil {
			t.Fatal(e)
		}
		e = ChainVerifier(roots)(tls.ConnectionState{PeerCertificates: []*x509.Certificate{parsed}})
		if i == 0 && e != nil {
			t.Fatal("permitted .tr rejected", e)
		}
		if i == 1 && e == nil {
			t.Fatal("chain-only verification erased Mozilla .tr constraint")
		}
	}
}
