package jupyter

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
)

// A packet contains one private JSON value. Notebook byte/item quotas belong
// to the existing Rust output materializer, not to this framing layer.
func readPacket(r io.Reader, value any) error {
	var size [4]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n == 0 {
		return errors.New("empty Jupyter bridge packet")
	}
	remaining := &io.LimitedReader{R: r, N: int64(n)}
	decoder := json.NewDecoder(remaining)
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF || remaining.N != 0 {
		return errors.New("invalid trailing Jupyter bridge packet data")
	}
	return nil
}

func writePacket(w io.Writer, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(body) == 0 || uint64(len(body)) > uint64(^uint32(0)) {
		return errors.New("Jupyter bridge packet length out of range")
	}
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(body)))
	if err := writeAll(w, size[:]); err != nil {
		return err
	}
	return writeAll(w, body)
}

func writeAll(w io.Writer, item []byte) error {
	for len(item) > 0 {
		n, err := w.Write(item)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		item = item[n:]
	}
	return nil
}
