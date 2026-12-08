// Package tlsroots supplies the frozen Mozilla anchors used by the SQL engines.
// It deliberately does not read the OS trust store or macOS Keychain.
package tlsroots

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	_ "embed"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"sync"
)

//go:embed mozilla-1.0.11.pem
var mozillaPEM []byte

const bundleSHA256 = "448ea15f2d597b3b3124dcb16064c8f31acf1371ef71696b8ed98a5df4800048"
const constrainedTUBITAK = "46edc3689046d53a453fb3104ab80dcaec658b2660ea1629dd7e867990648716"

// ParseCertificates strictly validates every CA certificate block, without selecting
// a trust store. Engines choose whether supplied CAs replace or supplement roots.
func ParseCertificates(data []byte) ([]*x509.Certificate, error) {
	var result []*x509.Certificate
	for len(bytes.TrimSpace(data)) > 0 {
		block, rest := pem.Decode(data)
		if block == nil {
			return nil, errors.New("invalid CA certificate PEM")
		}
		data = rest
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, e := x509.ParseCertificate(block.Bytes)
		if e != nil {
			return nil, errors.New("invalid CA certificate DER")
		}
		result = append(result, cert)
	}
	if len(result) == 0 {
		return nil, errors.New("CA certificate PEM contains no certificates")
	}
	return result, nil
}

func mozillaCertificates() ([]*x509.Certificate, error) {
	sum := sha256.Sum256(mozillaPEM)
	if hex.EncodeToString(sum[:]) != bundleSHA256 {
		return nil, errors.New("frozen Mozilla root bundle checksum mismatch")
	}
	certs, e := ParseCertificates(mozillaPEM)
	if e != nil {
		return nil, e
	}
	for _, c := range certs {
		sum = sha256.Sum256(c.Raw)
		if hex.EncodeToString(sum[:]) == constrainedTUBITAK {
			// Mozilla imposes this constraint on the trust anchor independently of
			// its signed certificate. crypto/x509 verifies these parsed fields even
			// though the original immutable certificate DER has no such extension.
			applyTUBITAKConstraint(c)
		}
	}
	return certs, nil
}

func applyTUBITAKConstraint(c *x509.Certificate) {
	c.PermittedDNSDomains = []string{".tr"}
	c.PermittedDNSDomainsCritical = true
	// Go's verifier first checks Extensions for this OID. Add only parsed
	// trust-anchor metadata; the immutable signed Raw certificate is unchanged.
	c.Extensions = append(c.Extensions, pkix.Extension{Id: []int{2, 5, 29, 30}, Critical: true, Value: []byte{0x30, 0x09, 0xa0, 0x07, 0x30, 0x05, 0x82, 0x03, '.', 't', 'r'}})
}

// frozenMozillaPool owns the parsed immutable embedded anchors. No caller gets
// this pool: Clone keeps caller additions and explicit CAs independent. Parsed
// trust-anchor constraints are applied before publication by sync.OnceValues.
var frozenMozillaPool = sync.OnceValues(func() (*x509.CertPool, error) {
	certs, err := mozillaCertificates()
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	for _, cert := range certs {
		pool.AddCert(cert)
	}
	return pool, nil
})

// Pool builds an independent root set. Explicit CA certificates supplement
// Mozilla anchors, as in source SQLx rustls, and never replace system roots.
func Pool(extraPEM []byte) (*x509.CertPool, error) {
	base, e := frozenMozillaPool()
	if e != nil {
		return nil, e
	}
	p := base.Clone()
	// SQLx's CertificateDer PEM iterator ignores text with no certificate
	// block. Keep this separate from strict ParseCertificates (Redis uses it).
	if bytes.Contains(extraPEM, []byte("-----BEGIN CERTIFICATE-----")) {
		extra, e := ParseCertificates(extraPEM)
		if e != nil {
			return nil, fmt.Errorf("explicit CA: %w", e)
		}
		for _, c := range extra {
			p.AddCert(c)
		}
	}
	return p, nil
}

// ChainVerifier preserves server-purpose certificate-chain validation while
// omitting DNS identity only at source-defined tunnel/server-name exceptions.
// The caller must still provide ServerName for SNI where its engine requires it.
func ChainVerifier(roots *x509.CertPool) func(tls.ConnectionState) error {
	return func(s tls.ConnectionState) error {
		if len(s.PeerCertificates) == 0 {
			return errors.New("TLS peer sent no certificate")
		}
		if roots == nil {
			return errors.New("TLS root store is absent")
		}
		intermediates := x509.NewCertPool()
		for _, c := range s.PeerCertificates[1:] {
			intermediates.AddCert(c)
		}
		_, e := s.PeerCertificates[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
		return e
	}
}
