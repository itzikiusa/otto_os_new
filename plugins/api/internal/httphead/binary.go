package httphead

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
)

const (
	// The Full host capture keeps one sentinel byte above the 25 MiB cap.
	maxGetBody = 25*1024*1024 + 1
	// A NUL prefix distinguishes body packets from JSON; each packet carries
	// its request ID and payload length using unsigned big-endian fields.
	getFrameHeader = 1 + 8 + 4
)

type getEnd struct {
	Done   bool `json:"done"`
	Capped bool `json:"capped"`
}

func (g *getStreams) pushBody(ctx context.Context, frame request, body io.Reader, operation string) (getEnd, *fault, error) {
	remaining := frame.MaxBytes
	packet := make([]byte, getFrameHeader+min(maxGetChunk, remaining))
	binary.BigEndian.PutUint64(packet[1:9], frame.ID)
	for remaining > 0 {
		space := min(len(packet)-getFrameHeader, remaining)
		n, err := body.Read(packet[getFrameHeader : getFrameHeader+space])
		if ctx.Err() != nil {
			return getEnd{}, streamFailure(operation, ctx, ctx.Err(), "body"), nil
		}
		if n > 0 {
			binary.BigEndian.PutUint32(packet[9:13], uint32(n))
			if writeErr := g.writePacket(packet[:getFrameHeader+n]); writeErr != nil {
				return getEnd{}, nil, writeErr
			}
			remaining -= n
		}
		if errors.Is(err, io.EOF) {
			return getEnd{Done: true}, nil, nil
		}
		if remaining == 0 {
			return getEnd{Done: true, Capped: true}, nil, nil
		}
		if err != nil {
			return getEnd{}, streamFailure(operation, ctx, err, "body"), nil
		}
	}
	return getEnd{Done: true, Capped: true}, nil, nil
}
