# Dynamic protobuf JSON codec

The leaf ports the JSON boundary in pinned
`crates/otto-apiclient/src/grpc.rs`, revision
`1f2ef5417569cd885d4768c34f10deca770c4b6d`, against prost-reflect 0.16.5,
prost/prost-types 0.14.4 and serde_json 1.0.151. The original oracle provenance
is retained in the parent package's testdata/json-oracle-provenance.json.
Prost-reflect and prost-types license texts and adaptation notice are included.

Frozen integration API:

```
type Resolver interface {
    protoregistry.MessageTypeResolver
    protoregistry.ExtensionTypeResolver
}
Decode(desc protoreflect.MessageDescriptor, raw []byte, resolver Resolver) (*dynamicpb.Message, error)
DecodeWire(desc protoreflect.MessageDescriptor, raw []byte, resolver Resolver) (*dynamicpb.Message, error)
Pretty(msg proto.Message, resolver Resolver) (string, error)
ValueJSON(msg proto.Message, resolver Resolver) ([]byte, error)
```

The parent owns host variable substitution/JSON preprocessing, request error
prefixes, descriptor loading, transport and stream aggregation. Decode returns
the source diagnostic suffix. An empty request body uses `{}` and the decoder
accepts trailing input because the source does not call Deserializer.end().
Pretty uses direct source serialization; ValueJSON represents the distinct
materialized Value path (including widening float32 before formatting). Source
response serialization failures produce Pretty's compact `serialize response`
error object and ValueJSON's `null`, without turning them into transport errors.

Protobuf descriptors, fields, messages and wire materialization use official Go
protobuf/dynamicpb. DecodeWire uses official protowire consumers for a source
descriptor-aware preflight: known wire types, UTF-8 strings, delimited merge
boundaries, groups, extensions and the source 100-level nested-message budget.
Source map merge intentionally ignores the incoming map tag's wire type; those
tags are normalized for Go materialization, preserving source-accepted input.
Absent proto2 required fields remain accepted through AllowPartial. The same
helper decodes Any payloads. Both raw and buffered Any input paths also use
AllowPartial when encoding their decoded payload, as prost's dynamic encoder
does. Incremental JSON map/array/scalar visitation delegates to the
existing shared Serde-compatible parser. There is no second JSON lexical
scanner or handwritten protobuf wire codec. Descriptor callbacks carry one
inherited JSON recursion budget through the shared AtDepth prefix APIs; this
preserves early typed/unknown-field errors without preparsing the whole body.

Fields are visited per encountered key, allowing source duplicate last-wins
behavior and key errors before colon/value parsing. Oneof conflicts are checked
after the incoming value is visited; ordinary null fields are skipped while
google.protobuf.Value/NullValue retain their special null representations.
Nonpresence numeric negative zero is omitted as source default, while repeated
and explicitly present values retain its sign.

Any fields before @type are buffered upstream as **serde_value::Value**, whose
maps collapse duplicate literal keys and use BTree traversal. Only those
captured entries are materialized through the existing orderedjson service;
their descriptor visitor sorts keys and preserves already normalized numeric
bits without serialization/reparsing or a second normalization. This boundary
differs from direct raw protobuf JSON and from the parent host Value boundary.

The original source corpus contains 53 inputs, each in raw and host-no-vars
mode: 106 rows, SHA-256
`5e84a4f5d603c82c1594ae783628960f177310cfb857c446e05275e481a9f6db`.
104 rows invoke the codec; two host-json rejections explicitly remain at the
parent preprocessing boundary. Tests compare acceptance, exact rejection text,
direct pretty text, compact materialized Value, official protobuf semantic
equality against actual source wire bytes, and wire-roundtrip pretty text.

Ordinary protobuf map ordering is source-nondeterministic: prost-reflect stores
those entries in Rust HashMap and serializes its iteration order. Eight fresh
source processes independently produced both orders for the corpus map case;
the coordinator report is reports/local/grpc-source-map-order-replays.json,
SHA-256 `007040fe85e63b1f017797e27788b3c762bf0a60d731f85e9fa2fc418c33f589`.
Only those ordinary map-entry order variants are normalized in the oracle
comparison. Message field order, WKT Struct order, formatting, scalar types,
wide integer strings and duplicate results retain exact assertions.

Observed REDs preceded codec/shared-prefix implementation. The first complete
original corpus gate passed in 1.284s. Subsequent source-backed adversarial
tests found and retained regressions for enum integral floats, mixed base64
alphabets, inherited recursion depth, WKT Value unset/nonfinite serialization,
repeated float signed zero and Any buffered nested duplicate collapse. The
complete leaf gate after the expanded source and wire repairs passed in 1.438s:

```
GOMAXPROCS=2 dev/go test -p 2 -race ./internal/apiclient/grpc/jsoncodec
```

The coordinator captured three additional actual source corpora under this
leaf's testdata (raw and host modes): adversarial-source.jsonl, 116 rows,
SHA-256 `cd07ab050689ee8894fe74a0959a580ec11a03fed036247f24a98ff2bd7432ad`;
buffered-source.jsonl, 16 rows,
`c764684c801903c24f50b22c3fbb8cd804146eff371d29e238a468ce8a5c449d`;
numeric-source.jsonl, 120 rows,
`d3643a0d31cc41cb596c1a9a4de96cabed922630cb30f734530623a2e6136428`.
All 358 JSON rows retain exact source assertions, apart from the explicit host
preprocessing boundary and source-randomized ordinary map order above. Source
JSON acceptance and a subsequent prost wire recursion failure are separate
assertions: accepted depth-125/126 JSON is not relabeled rejected JSON when its
source forced wire roundtrip exceeds the independent wire budget.

The parent testdata additionally contains 50 actual wire rows, all checked for
acceptance, exact errors and accepted Pretty/Value outputs: wire-oracle-source.jsonl
(8, `77b75d43049383f42a23cbe5e456465bde43a9f318ba616d75933c1588837a02`),
wire-noncanonical-source.jsonl (34,
`371984b65913a40b4efbf4fe24fb11695adce509032629f17546316944e0b0c3`),
and wire-proto2-source.jsonl (8,
`4e187c88cfb8218d8576e89500d3702c3d750fa678992da23bc184e07ae0283d`).
The missing DecodeWire API was observed RED first; the controls then exposed an
exact unknown-EndGroup diagnostic difference, retained and repaired before the
full race pass. The controls include permissive noncanonical map tags, overlong
varints, packed/unpacked lists, opaque unknown bytes, extensions, declared and
unknown groups, missing required fields, length overruns and depth 99–102.

These corpora do not certify every protobuf/WKT combination or whole-app
readiness. In particular, outgoing invalid WKT payload combinations beyond the
recorded source cases remain follow-up review surfaces. The proto2 partial Any
regression was first observed failing in both raw and buffered paths, then the
complete race gate passed in 1.438s (log /tmp/otto-grpc-jsoncodec-final-race.log).
The parent subsequently ran the combined private RPC/reflection/codec/TLS-root
race gate: engine 23.660s (including its actual 20-second reflection fixture),
jsoncodec 1.339s, tlsroots 1.358s, exit 0, recorded in
/tmp/otto-grpc-final-combined-race.log. This is scoped integration evidence.
Native/Rust oracle execution belongs to the
coordinator; these Go tests use only synthetic descriptors and private memory.

An opt-in single-operation allocation probe constructs a 4 MiB bytes payload
at nested-message depth 100, outside the measured region, then validates the
decoded payload. Before optimization it observed 848,943,784 allocated bytes,
814 mallocs and 37,017,000 ns for DecodeWire; heap before/after was 4,714,240 /
21,561,704 bytes. These are one process's Go runtime counters, not peak RSS,
whole-app measurements or a benchmark against the original application.
Command: `OTTO_GRPC_WIRE_ALLOCATION=1 GOMAXPROCS=2 dev/go test -p 2 ./internal/apiclient/grpc/jsoncodec -run '^TestWirePreflightAllocationMeasurement$' -count=1 -v`.
The result is retained in /tmp/otto-grpc-wire-allocation-before.log.

After coordinator approval, the preflight was changed to validate original
bytes without reconstructing nested messages. It records offsets only for
source-permissive noncanonical known-map tags. If needed, one whole-wire copy
corrects only those tag bytes' low three wire-type bits, retaining overlong tag
widths, all length prefixes and all payload bytes. Canonical inputs require no
normalization copy. Official dynamicpb still owns decoded field storage.

Both canonical and deep noncanonical-map allocation regressions were observed
RED at approximately 849 MB, exceeding a generous 25,165,824-byte ceiling.
After the change they allocated 4,239,672 / 8,442,656 bytes respectively and
retained the exact payload, decoded map value and caller-owned input bytes.
The dirty case deliberately uses an overlong map tag at depth 100, so retaining
tag width is necessary for all enclosing length prefixes to remain correct.
The unchanged opt-in measurement then reported 4,239,736 allocated bytes,
409 mallocs, 434,500 ns and heap before/after 4,714,352 / 8,954,088 bytes
(/tmp/otto-grpc-wire-allocation-after.log). Timings are single-run observations,
not performance acceptance thresholds. The regression asserts allocation only.

The complete leaf race suite, including all 358 JSON and 50 wire source rows,
passed after optimization in 1.453s, recorded in
/tmp/otto-grpc-jsoncodec-allocation-final-race.log. Frozen production wire.go
SHA-256 is `73efd37c4bc1af859b9c60aac5580531a6390f4cef979e0ea6b64f2310f0dde4`;
wire_allocation_test.go SHA-256 is
`70f699b79f378d6529419e1a280fec64224d83777c274273c0c4adbf98eab451`.
The prior combined parent integration result above predates this optimization;
the new parent integration gate is owned by that package's coordinator.

The shared ordered JSON service subsequently corrected source-f64 materialization:
floating JSON tokens now become actual float64 values with source-selected
IEEE bits; signed/unsigned integer tokens remain json.Number. This exposed four
actual buffered-source oracle regressions (double parser bits and float
fraction, raw and host). Their exact RED is recorded in
/tmp/otto-grpc-buffered-float-materialization-red.log. The leaf now accepts those
materialized bits directly in floating/integer-valued-float conversions and
numeric WKT Value, without serializing or normalizing a second time. Floating
enum values remain rejected, preserving their distinction from integer tokens.
A separate first-RED regression also retains buffered integer-valued floats,
numeric WKT Value, repeated signed zero and enum floating-kind rejection.
The shared ordered service was not changed by this repair.

The full leaf race suite then passed in 1.466s with all source and allocation
controls (/tmp/otto-grpc-jsoncodec-buffered-final-race.log). Changed production
hashes: decode.go
`50049498237a61861c78126cc8a9f781f9a2565f83468828e6de939b1daeee71`,
buffered.go `c17b69cf17f62db54233683e9b1c328b6f6b4dc455ef8521115999d82fbfe9ad`.
