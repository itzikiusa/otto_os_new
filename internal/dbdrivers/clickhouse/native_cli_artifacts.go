package clickhouse

// Download7f43a3c4... is an official self-extracting transport artifact, not a
// runnable catalog identity. The root reproduced its deterministic expansion
// to this materialized26.10 runtime before catalog and five-gate qualification.
const nativeCLIMaterialized2610SHA = "96399ddf8dd9edcfaf2807b901fcda4453059ccc8852546b4e2c49144688a63d"

type nativeCLIArtifact struct {
	SHA256                                 string
	Formats, QualifiedFormats              []FormatInfo
	TLSQualified, ManagedReadonlyQualified bool
}

// Return owned catalog/qualification slices. A caller's explicit qualification
// can intersect this artifact's local directions, never another artifact's.
func nativeCLIArtifactForSHA(sha string) (nativeCLIArtifact, bool) {
	var formats []FormatInfo
	switch sha {
	case nativeCLICatalogArtifactSHA:
		formats = nativeCLILocalCatalog
	case nativeCLIMaterialized2610SHA:
		formats = nativeCLIMaterialized2610Catalog
	default:
		return nativeCLIArtifact{}, false
	}
	// Both selected artifacts passed real CSV/JSON/TLS/managed-readonly matrices.
	// Latest report: clickhouse2610-materialized-native-fivegate-20261026.
	// TSV's plaintext-only qualification does not authorize TSV over TLS.
	return nativeCLIArtifact{
		SHA256: sha, Formats: append([]FormatInfo(nil), formats...),
		QualifiedFormats: []FormatInfo{{Name: "CSVWithNames", Input: true, Output: true}, {Name: "JSONEachRow", Input: true, Output: true}},
		TLSQualified:     true, ManagedReadonlyQualified: true,
	}, true
}

var nativeCLIMaterialized2610Catalog = []FormatInfo{
	{Name: "Arrow", Input: true, Output: true},
	{Name: "ArrowStream", Input: true, Output: true},
	{Name: "Avro", Input: true, Output: true},
	{Name: "AvroConfluent", Input: true, Output: true},
	{Name: "BSONEachRow", Input: true, Output: true},
	{Name: "Buffers", Input: true, Output: true},
	{Name: "CSV", Input: true, Output: true},
	{Name: "CSVWithNames", Input: true, Output: true},
	{Name: "CSVWithNamesAndTypes", Input: true, Output: true},
	{Name: "CapnProto", Input: true, Output: true},
	{Name: "CustomSeparated", Input: true, Output: true},
	{Name: "CustomSeparatedIgnoreSpaces", Input: true, Output: false},
	{Name: "CustomSeparatedIgnoreSpacesWithNames", Input: true, Output: false},
	{Name: "CustomSeparatedIgnoreSpacesWithNamesAndTypes", Input: true, Output: false},
	{Name: "CustomSeparatedWithNames", Input: true, Output: true},
	{Name: "CustomSeparatedWithNamesAndTypes", Input: true, Output: true},
	{Name: "Form", Input: true, Output: false},
	{Name: "Freeform", Input: true, Output: false},
	{Name: "GeoJSON", Input: true, Output: true},
	{Name: "Hash", Input: false, Output: true},
	{Name: "HiveText", Input: true, Output: true},
	{Name: "JSON", Input: true, Output: true},
	{Name: "JSONAsObject", Input: true, Output: false},
	{Name: "JSONAsString", Input: true, Output: false},
	{Name: "JSONColumns", Input: true, Output: true},
	{Name: "JSONColumnsWithMetadata", Input: true, Output: true},
	{Name: "JSONCompact", Input: true, Output: true},
	{Name: "JSONCompactColumns", Input: true, Output: true},
	{Name: "JSONCompactEachRow", Input: true, Output: true},
	{Name: "JSONCompactEachRowWithNames", Input: true, Output: true},
	{Name: "JSONCompactEachRowWithNamesAndTypes", Input: true, Output: true},
	{Name: "JSONCompactEachRowWithProgress", Input: false, Output: true},
	{Name: "JSONCompactStrings", Input: false, Output: true},
	{Name: "JSONCompactStringsEachRow", Input: true, Output: true},
	{Name: "JSONCompactStringsEachRowWithNames", Input: true, Output: true},
	{Name: "JSONCompactStringsEachRowWithNamesAndTypes", Input: true, Output: true},
	{Name: "JSONCompactStringsEachRowWithProgress", Input: false, Output: true},
	{Name: "JSONEachRow", Input: true, Output: true},
	{Name: "JSONEachRowWithProgress", Input: false, Output: true},
	{Name: "JSONL", Input: true, Output: true},
	{Name: "JSONLines", Input: true, Output: true},
	{Name: "JSONObjectEachRow", Input: true, Output: true},
	{Name: "JSONStrings", Input: false, Output: true},
	{Name: "JSONStringsEachRow", Input: true, Output: true},
	{Name: "JSONStringsEachRowWithProgress", Input: false, Output: true},
	{Name: "LineAsString", Input: true, Output: true},
	{Name: "LineAsStringWithNames", Input: false, Output: true},
	{Name: "LineAsStringWithNamesAndTypes", Input: false, Output: true},
	{Name: "MD", Input: false, Output: true},
	{Name: "Markdown", Input: false, Output: true},
	{Name: "MsgPack", Input: true, Output: true},
	{Name: "MySQLDump", Input: true, Output: false},
	{Name: "MySQLWire", Input: false, Output: true},
	{Name: "NDJSON", Input: true, Output: true},
	{Name: "Native", Input: true, Output: true},
	{Name: "Npy", Input: true, Output: true},
	{Name: "Null", Input: false, Output: true},
	{Name: "ODBCDriver2", Input: false, Output: true},
	{Name: "ORC", Input: true, Output: true},
	{Name: "One", Input: true, Output: false},
	{Name: "PNG", Input: false, Output: true},
	{Name: "Parquet", Input: true, Output: true},
	{Name: "ParquetMetadata", Input: true, Output: false},
	{Name: "PostgreSQLWire", Input: false, Output: true},
	{Name: "Pretty", Input: false, Output: true},
	{Name: "PrettyCompact", Input: false, Output: true},
	{Name: "PrettyCompactMonoBlock", Input: false, Output: true},
	{Name: "PrettyCompactNoEscapes", Input: false, Output: true},
	{Name: "PrettyCompactNoEscapesMonoBlock", Input: false, Output: true},
	{Name: "PrettyJSONEachRow", Input: false, Output: true},
	{Name: "PrettyJSONLines", Input: false, Output: true},
	{Name: "PrettyMonoBlock", Input: false, Output: true},
	{Name: "PrettyNDJSON", Input: false, Output: true},
	{Name: "PrettyNoEscapes", Input: false, Output: true},
	{Name: "PrettyNoEscapesMonoBlock", Input: false, Output: true},
	{Name: "PrettySpace", Input: false, Output: true},
	{Name: "PrettySpaceMonoBlock", Input: false, Output: true},
	{Name: "PrettySpaceNoEscapes", Input: false, Output: true},
	{Name: "PrettySpaceNoEscapesMonoBlock", Input: false, Output: true},
	{Name: "Prometheus", Input: false, Output: true},
	{Name: "Protobuf", Input: true, Output: true},
	{Name: "ProtobufList", Input: true, Output: true},
	{Name: "ProtobufSingle", Input: true, Output: true},
	{Name: "Puffin", Input: true, Output: false},
	{Name: "PuffinMetadata", Input: true, Output: false},
	{Name: "Raw", Input: true, Output: true},
	{Name: "RawBLOB", Input: true, Output: true},
	{Name: "RawWithNames", Input: true, Output: true},
	{Name: "RawWithNamesAndTypes", Input: true, Output: true},
	{Name: "Regexp", Input: true, Output: false},
	{Name: "RowBinary", Input: true, Output: true},
	{Name: "RowBinaryWithDefaults", Input: true, Output: false},
	{Name: "RowBinaryWithNames", Input: true, Output: true},
	{Name: "RowBinaryWithNamesAndTypes", Input: true, Output: true},
	{Name: "RowBinaryWithNamesAndTypesAndDefaults", Input: true, Output: false},
	{Name: "SQLInsert", Input: false, Output: true},
	{Name: "SQLite", Input: true, Output: true},
	{Name: "TSKV", Input: true, Output: true},
	{Name: "TSV", Input: true, Output: true},
	{Name: "TSVRaw", Input: true, Output: true},
	{Name: "TSVRawWithNames", Input: true, Output: true},
	{Name: "TSVRawWithNamesAndTypes", Input: true, Output: true},
	{Name: "TSVWithNames", Input: true, Output: true},
	{Name: "TSVWithNamesAndTypes", Input: true, Output: true},
	{Name: "TabSeparated", Input: true, Output: true},
	{Name: "TabSeparatedRaw", Input: true, Output: true},
	{Name: "TabSeparatedRawWithNames", Input: true, Output: true},
	{Name: "TabSeparatedRawWithNamesAndTypes", Input: true, Output: true},
	{Name: "TabSeparatedWithNames", Input: true, Output: true},
	{Name: "TabSeparatedWithNamesAndTypes", Input: true, Output: true},
	{Name: "Template", Input: true, Output: true},
	{Name: "TemplateIgnoreSpaces", Input: true, Output: false},
	{Name: "Values", Input: true, Output: true},
	{Name: "Vertical", Input: false, Output: true},
	{Name: "XML", Input: false, Output: true},
}
