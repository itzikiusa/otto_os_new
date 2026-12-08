# Frozen Mozilla roots

Source: official crates.io webpki-roots **1.0.11**, latest non-yanked stable
release verified 2026-10-23 via https://crates.io/api/v1/crates/webpki-roots.
Release UTC: 2026-10-23T08:25:08.250247Z.
Repository: https://github.com/rustls/webpki-roots.
License: CDLA-Permissive-2.0; full upstream LICENSE is included here.

Official crate archive SHA256:
f5f280bbb2b287bc8e7de7e3852945a0ff50d1bbcb5ed42b6c7a568c546df171
Generated src/lib.rs SHA256:
ca823883bfe1d1225a74d34e7b57c754dc2e2a8dd990fdcba556c0f4f3563e90
Extracted public PEM bundle SHA256:
448ea15f2d597b3b3124dcb16064c8f31acf1371ef71696b8ed98a5df4800048

Extraction: concatenate each full BEGIN/END CERTIFICATE block from generated
src/lib.rs comments, stripping only the `   * ` comment prefix and retaining
one trailing newline per block. There are118 certificates. No network request
occurs at runtime. An intentional dependency update requires updating the frozen
hash and source/data verification fixtures together.

Source compatibility difference: frozen Rust source used1.0.10 with120 anchors.
Latest1.0.11 removes two roots, adds none:
125609aa301da0a249b97a8239cb6a34216f44dcac9f3954b14292f2e8c8608f
bc4d809b15189d78db3e1d8cf4f9726a795da1643ca5f1358e1ddb0edc0d7eb3
This deliberate latest-stable trust update can reject chains accepted by the
older source build. It does not add an OS trust store or additional anchors.

Both releases impose a separate generated trust-anchor constraint on TUBITAK
46edc3689046d53a453fb3104ab80dcaec658b2660ea1629dd7e867990648716:
only DNS names under `.tr`. This is absent from the signed certificate DER.
roots.go sets crypto/x509's parsed PermittedDNSDomains, critical flag and
name-constraint extension metadata before adding that certificate to the pool,
retaining the original signed Raw/fingerprint. Go checks the extension OID before
enforcing parsed fields; a cryptographic permitted/rejected chain fixture covers
this behavior. No signed certificate bytes are replaced or synthesized.

Explicit SQL CA material supplements this root set. Redis's source native-root
policy is different and must not be silently changed to use this helper.
