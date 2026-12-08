package clickhouse

import "strings"

func fileDirectionEncodings(enabled bool, encodings ...string) []string {
	if !enabled {
		return []string{}
	}
	return append([]string{}, encodings...)
}
func httpFileFormats(formats []FormatInfo) []FileFormatCapability {
	out := make([]FileFormatCapability, 0, len(formats))
	for _, f := range formats {
		out = append(out, FileFormatCapability{Name: f.Name, Input: f.Input, Output: f.Output, InputEncodings: fileDirectionEncodings(f.Input, "identity", "gzip", "zstd"), OutputEncodings: fileDirectionEncodings(f.Output, "identity", "gzip", "zstd"), Settings: true})
	}
	return out
}
func nativeFileCapabilities(formats []FormatInfo, enabled bool) RawCapabilities {
	caps := RawCapabilities{Transport: "native", NativeBlocks: true, FileFormats: []FileFormatCapability{}, Reasons: []string{"Arbitrary raw FORMAT bytes require an explicitly selected HTTP connection or an available native file codec."}}
	if !enabled {
		return caps
	}
	caps.Reasons = []string{"The selected server catalog does not expose a supported Native file format."}
	for _, f := range formats {
		if !strings.EqualFold(f.Name, "Native") {
			continue
		}
		caps.FileFormats = append(caps.FileFormats, FileFormatCapability{Name: f.Name, Input: f.Input, Output: f.Output, InputEncodings: fileDirectionEncodings(f.Input, "identity"), OutputEncodings: fileDirectionEncodings(f.Output, "identity"), Settings: false})
		caps.Import, caps.Export = f.Input, f.Output
		caps.NativeFormats = f.Input || f.Output
	}
	if caps.NativeFormats {
		caps.Reasons = []string{"Native file transfers support only Native format with identity artifact encoding."}
	}
	return caps
}
