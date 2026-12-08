# Telemetry HTTP leaf, authored checkpoint

This source route port retains nine path shapes and eleven explicit bindings
(GET also serves HEAD) from revision1f2ef5417569cd885d4768c34f10deca770c4b6d.
`New` requires the actual collector Service, SettingsRepo and host auth/policy
adapters. The daemon helper supplies real auth and Usage:Admin policy; each
handler also requires root authority after source extraction. It is not yet
mounted in application.go.

Config persists the real application_telemetry setting before Configure under a
process-wide write mutex. Ingest preserves typed/deny-unknown fields,131072 byte
limit,100 spans, exact eight source operation names/component/kind restrictions,
http.route rejection and validation of the complete batch before recording.
Disabled ingestion still validates and returns accepted0. Existing shared serde
schemas are copied rather than replaced by permissive decoding. Trusted response
DTOs use the established usagehttp string-token serializer to preserve source
safe-symbol escaping and numeric lexemes; no Value/f64 round trip occurs.

`source-assertions.json` records every original expression and exact Go predicate
for both source-local cases/eight assertion macro sites. Looped rejected names
still execute each fixture entry. The preserved testdata/contracts/ui-ingest.json
is the producer input, not an invented replacement. Independent expression review
is pending; the immutable global baseline ledger is untouched.

Private tests use real isolated SQLite settings and the actual buffer-only
collector Service. They do not start a collector/engine, manufacture readiness or
certify managed delivery. HTTP/error/privacy/settings/HEAD/query/path contracts
pass the full race gate2.557s in /tmp/otto-telemetry-host-http-full-race.log, with
leaf1.148s and collector10.769s. Earlier missing API RED is retained separately.
Exact single Invalid prefix regression failed0.628s before correction; source
safe-symbol response regression failed0.437s before serializer reuse. The final
safe-symbol plus >JS-safe exact integer response check passed race1.446s in
/tmp/otto-telemetry-http-response-final-race.log. No tests were weakened.

The new daemon helper's private original-body/Close and real auth/managed-token
checks are separate evidence. Actual mounted routes, source middleware spans,
server.blocking context binding, genuine Wails-owned attribution and other
ignored/native requirements remain pending. Root's exact source25 native case
is historical evidence for that isolated case, not this new host integration.


Independent host/HTTP review preserved actual Usage:Admin-versus-root and
schema-copy controls. It found a source numeric-query diagnostic mismatch:
Axum's serde_path_to_error includes the `hours: ` field path. Owner replay of the
unchanged overlay failed0.643s before the one-prefix fix, then permanent identical
assertions passed race1.708s. Independent unchanged-overlay recheck passed1.760s
in /tmp/otto-telemetry-query-independent-recheck.log. Its three controls preserve
invalid digit, empty string and u32 overflow messages. No query policy was relaxed.
