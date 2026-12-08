# Otto's narrowly patched MySQL client

Upstream: github.com/go-sql-driver/mysql v1.10.1, tag commit
7ca26e801d130be8be84c1e265be71784f6f70c1. Original production files,
module manifests and MPL2.0 LICENSE were copied from the coordinator's pinned
Go module cache. UPSTREAM-SHA256.json records every original copied byte hash.
Original copyright/license headers are retained. No user data is included.

The intended patch is limited to source-required per-connection LOCAL INFILE
capability, exact-filename one-shot owned byte grants, server SQL-mode access
and cleanup. Shared connections default to no LOCAL_FILES. The global file and
reader registries must never supply bytes in this fork, even if server requests
an unexpected filename or older public registry APIs were called elsewhere.

Otto accesses the extra connection API only through database/sql.Conn.Raw while
holding that native connection. A request-owned pool is used for authorized
host-file execution; ordinary pools cannot acquire host-file authority.

Implementation and verification status are recorded in docs/parity/db-drivers.md
in the parent repository. Copying upstream code does not establish patch parity.

An additional coordinator-approved accessor in result.go, CurrentResult(),
returns deep copies of existing per-command affectedRows/insertIds indexes.
Upstream Query/Rows skip zero-column OK acknowledgements; source Otto preserves
those CALL/EXECUTE boundaries. This accessor changes no wire parsing/auth logic.
The engine must exclude a failed/uncompleted header's final zero slot, capture
only while holding the current connection, and recheck lifecycle authority.
Private native multiple-result/late-error fixtures establish the boundary.

A coordinator-approved read-only Rows.NativeColumnMetadata accessor returns
copied type/flags/full16bit collation/length/decimals. Upstream's public type
names discard BIT unsigned flags and TINYINT display width; its internal
collation field keeps only the low byte. The patch retains the already-read
full collation scalar at the same metadata offset without changing parsing
control flow, authentication or protocol interpretation. Out-of-range indexes
return false. Native fixtures cover BOOLEAN, unsigned BIT and collations319/63.

A further coordinator-approved NativeValueLengths accessor returns an independent
copy of the last successful text-protocol row's original value byte lengths,
with -1 for SQL NULL. The existing length-encoded byte slice is measured before
upstream integer/float conversion; values, auth and protocol decisions are
unchanged. Length validity clears before each Next, result transition and Close.
This preserves source response-byte budget decisions for YEAR and leading-zero
integers without exposing mutable buffers or payload contents. Tests first
reproduced the source budget difference, then undefined accessor API; native
fixtures cover copied lengths, NULL and unchanged converted values.
