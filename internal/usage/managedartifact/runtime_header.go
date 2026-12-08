package managedartifact

import (
	"encoding/binary"
	"errors"
	"io"
)

// VerifyRuntimeHeader supplements exact whole-file size/SHA verification with
// a fixed architecture/type check. It deliberately reads only the canonical
// 32-byte Mach-O64 header: parsing symbols/strings would allocate hundreds of
// megabytes for this qualified binary and provides no additional pin identity.
// Callers must still verify the complete trusted runtime hash and file identity.
func VerifyRuntimeHeader(source io.ReaderAt) error {
	if source == nil {
		return errors.New("runtime header source is required")
	}
	var header [32]byte
	n, err := source.ReadAt(header[:], 0)
	if err != nil {
		return err
	}
	if n != len(header) {
		return io.ErrUnexpectedEOF
	}
	if binary.LittleEndian.Uint32(header[0:4]) != 0xfeedfacf ||
		binary.LittleEndian.Uint32(header[4:8]) != 0x0100000c ||
		binary.LittleEndian.Uint32(header[12:16]) != 2 {
		return errors.New("runtime is not a canonical little-endian64-bit arm64 Mach-O executable")
	}
	return nil
}
