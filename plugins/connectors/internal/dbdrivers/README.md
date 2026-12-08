# Native database drivers

The initial native DB driver code and fixtures come from the Otto Go rewrite
checkout at `6ebb7b5ec09c367888fd0570547d8cf74861f889`. Import paths point to
this module. `REWRITE-LICENSE` contains the source notice. The TLS bundle
retains its own license and provenance under `tlsroots/`.

| Engine | Verified fixture coverage | Client |
| --- | --- | --- |
| MySQL | Authentication, metadata and grants, scoped and batched query results, cancellation, streaming export, connection-local one-shot LOCAL INFILE | MySQL v1.10.1 with the preserved local fork |
| PostgreSQL | Authentication and TLS, schema and grants, scoped and multi-results queries, deadlines and cancellation, EXPLAIN, streaming export | pgx v5.11.0 |
| MongoDB | Native BSON wire and TLS, commands and SQL translation, schema and completion, EJSON, paging, import/export, tracked cancel and controlled mongosh execution | mongo-driver v2.9.2 |
| ClickHouse | HTTP and native wire, typed and compressed result bodies, metadata, deadline/cancel, EXPLAIN, streaming and raw file transport | clickhouse-go v2.49.0 and the preserved ch-go v0.74.0 fork |
| Redis | RESP framing and bounds, authentication/TLS, schema and queries, generation-safe close, buffered export, DB Watch | Standard library |

`internal/dbconfig` contains the resolved configuration and TLS parsing.
The host owns connection resolution, profile and secret storage, SSH tunnels,
authorization and reviewed write state. The driver config rejects generic JSON
serialization. The worker boundary needs an explicit, private request DTO.

Current Rust compatibility additions refer to
`371648f89e213d9667ba26be26a30b00f07b5054`. Redis DB Watch reads use pipelined
bounded previews, skip missing or duplicate keys, and tolerate denied MEMORY
access. Schema browsing learns the current server version and preserves the
INFO fallback for restricted Redis credentials. DB result columns expose the
binary transport flag and preserve base64 encoding for arbitrary Redis bytes.
MySQL uses the native collation to distinguish binary results from text. PostgreSQL
preserves decimal display scale, nonfinite numeric values and BIT/VARBIT text.
MongoDB retains Int32 fields and handles the source mongosh show helpers.

## Fixture verification

Set `OTTO_SQLAST_WORKER` and `OTTO_SQL_AST_TEST_BINARY` to the absolute path of
the built Otto SQL AST worker. The Mongo SQL test and SQL AST round trips use
that real worker. Run:

```sh
go test -mod=readonly -p 2 -count=1 ./internal/dbdrivers/... ./internal/core ./internal/orderedjson ./internal/rustfloat ./internal/sqlast
```

The drivers' network tests use owned loopback sockets, in-memory peers and
fixture credentials. This verifies the imported native driver and shared
helper suites. It leaves current Rust drift (including Mongo process controls,
newer catalog behavior and native connection retry details), existing REST/MCP caller integration and native
end-to-end coverage to the corresponding parity checks.
