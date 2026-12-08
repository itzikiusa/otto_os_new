//go:build unix

package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"syscall"

	"github.com/itzikiusa/otto-plugin-vault/internal/workertelemetry"
)

const (
	mappedTraceFlag  uint32 = 1 << 31
	mappedReadFlag   uint32 = 1 << 30
	traceparentBytes        = 55
)

func runMappedMode(snapshot, socket *os.File) error {
	info, err := snapshot.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != maxIndexNoteBytes {
		return errors.New("invalid note body snapshot descriptor")
	}
	mapped, err := syscall.Mmap(int(snapshot.Fd()), 0, maxIndexNoteBytes, syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return err
	}
	defer syscall.Munmap(mapped)
	return noteBodyMapped(socket, socket, mapped)
}

func noteBodyMapped(input io.Reader, output io.Writer, snapshot []byte) error {
	var header [4]byte
	for {
		if _, err := io.ReadFull(input, header[:]); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		frame := binary.BigEndian.Uint32(header[:])
		length := frame &^ (mappedTraceFlag | mappedReadFlag)
		if uint64(length) > uint64(len(snapshot)) {
			return errors.New("note body exceeds snapshot size")
		}
		var offset uint32
		isRead := frame&mappedReadFlag != 0
		if isRead {
			if _, err := io.ReadFull(input, header[:]); err != nil {
				return err
			}
			offset = binary.BigEndian.Uint32(header[:])
			if offset > length {
				return errors.New("note body offset exceeds snapshot size")
			}
		}
		var invocation workertelemetry.Invocation
		if frame&mappedTraceFlag != 0 {
			var parent [traceparentBytes]byte
			if _, err := io.ReadFull(input, parent[:]); err != nil {
				return err
			}
			invocation = workertelemetry.StartTraceparent(string(parent[:]))
		}
		var digest string
		if isRead {
			// Hash the same raw bytes the host returns, before slicing away
			// the frontmatter from Markdown metadata.
			hash := sha256.Sum256(snapshot[:length])
			digest = hex.EncodeToString(hash[:])
		}
		reply, err := encodeNoteBodyProjection(string(snapshot[offset:length]), invocation, frame == 0, digest)
		if err != nil {
			return err
		}
		binary.BigEndian.PutUint32(header[:], uint32(len(reply)))
		if err := writeNoteFramePart(output, header[:]); err != nil {
			return err
		}
		if err := writeNoteFramePart(output, reply); err != nil {
			return err
		}
	}
}
