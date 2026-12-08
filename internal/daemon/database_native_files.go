package daemon

import (
	"otto/internal/config"
	"otto/internal/dbdrivers/rawtransfer"
)

// databaseNativeFileLimits enables the implemented Native/identity file path in
// ordinary app composition. It neither changes query-transport limits nor adds
// CSV/JSON codecs to native connections. Raw HTTP retains the server catalog.
// The artifact bound follows the existing configured transfer spool budget;
// these per-block/allocation bounds are not an aggregate heap or RSS quota.
func databaseNativeFileLimits(options BootOptions) rawtransfer.NativeFileLimits {
	if options.NativeFileTransfers != nil {
		return *options.NativeFileTransfers
	}
	maximum := options.TransferSpoolBytes
	if maximum == 0 {
		maximum = config.DefaultTransferSpoolBytes
	}
	return rawtransfer.NativeFileLimits{
		MaxColumns: 256, MaxRowsPerBlock: 100000, MaxElements: 1000000,
		MaxAllocationBytes: 16 << 20, MaxBytes: maximum,
	}
}
