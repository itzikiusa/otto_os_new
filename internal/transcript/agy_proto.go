package transcript

import (
	"math"
	"strings"
	"unicode/utf8"
)

type protoField struct {
	number uint32
	kind   byte
	value  uint64
	data   []byte
}

func readProtoVarint(buf []byte, pos int) (uint64, int, bool) {
	var result uint64
	shift := uint(0)
	for pos < len(buf) {
		b := buf[pos]
		pos++
		if shift < 64 {
			result |= uint64(b&127) << shift
		}
		if b&128 == 0 {
			return result, pos, true
		}
		shift += 7
		if shift > 70 {
			return 0, pos, false
		}
	}
	return 0, pos, false
}
func eachProto(buf []byte, visit func(protoField)) {
	pos := 0
	for pos < len(buf) {
		tag, next, ok := readProtoVarint(buf, pos)
		if !ok {
			return
		}
		pos = next
		number := tag >> 3
		if number == 0 || number > math.MaxUint32 {
			return
		}
		f := protoField{number: uint32(number), kind: byte(tag & 7)}
		switch f.kind {
		case 0:
			value, next, ok := readProtoVarint(buf, pos)
			if !ok {
				return
			}
			pos = next
			f.value = value
		case 1:
			if len(buf)-pos < 8 {
				return
			}
			pos += 8
		case 2:
			size, next, ok := readProtoVarint(buf, pos)
			if !ok || size > uint64(len(buf)-next) {
				return
			}
			f.data = buf[next : next+int(size)]
			pos = next + int(size)
		case 5:
			if len(buf)-pos < 4 {
				return
			}
			pos += 4
		default:
			return
		}
		visit(f)
	}
}
func protoText(raw []byte) *string {
	if !utf8.Valid(raw) {
		return nil
	}
	s := strings.TrimSpace(string(raw))
	return nonempty(s)
}
func parseProtoTimestampMS(raw []byte) *int64 {
	var sec, nanos int64
	eachProto(raw, func(f protoField) {
		if f.kind == 0 {
			switch f.number {
			case 1:
				sec = int64(f.value)
			case 2:
				nanos = int64(f.value)
			}
		}
	})
	if sec <= 0 || sec > math.MaxInt64/1000 {
		return nil
	}
	nanos = max(int64(0), min(nanos, int64(999999999)))
	ms := sec * 1000
	if ms > math.MaxInt64-nanos/1000000 {
		return nil
	}
	ms += nanos / 1000000
	return &ms
}

type rawBotUsage struct {
	modelEnum, input, totalOutput, cacheWrite, cacheRead, reasoning, completion uint64
	botID, responseID, modelOverride                                            *string
}

func parseBotUsage(raw []byte) *rawBotUsage {
	u := rawBotUsage{}
	eachProto(raw, func(f protoField) {
		if f.kind == 0 {
			switch f.number {
			case 1:
				u.modelEnum = f.value
			case 2:
				u.input = f.value
			case 3:
				u.totalOutput = f.value
			case 4:
				u.cacheWrite = f.value
			case 5:
				u.cacheRead = f.value
			case 9:
				u.reasoning = f.value
			case 10:
				u.completion = f.value
			}
		} else if f.kind == 2 {
			switch f.number {
			case 7:
				if s := protoText(f.data); s != nil {
					u.botID = s
				}
			case 11:
				if s := protoText(f.data); s != nil {
					u.responseID = s
				}
			case 12:
				if s := protoText(f.data); s != nil {
					u.modelOverride = s
				}
			}
		}
	})
	if u.input == 0 && u.totalOutput == 0 && u.cacheWrite == 0 && u.cacheRead == 0 && u.reasoning == 0 && u.completion == 0 {
		return nil
	}
	return &u
}
func (u rawBotUsage) output() uint64 {
	if u.completion > 0 || u.reasoning > 0 {
		return satAdd(u.completion, u.reasoning)
	}
	return u.totalOutput
}
func (u rawBotUsage) completionOnly() uint64 {
	if u.completion > 0 || u.reasoning > 0 {
		return u.completion
	}
	return u.totalOutput
}
func (u rawBotUsage) resolvedModel() *string {
	if u.modelOverride != nil {
		if s := NormalizeAgyModel(*u.modelOverride); s != nil {
			return s
		}
	}
	return NormalizeAgyModelEnum(u.modelEnum)
}
func (u rawBotUsage) baseKeys() []string {
	keys := []string{}
	if u.responseID != nil {
		keys = append(keys, "resp:"+*u.responseID)
	}
	if u.botID != nil {
		keys = append(keys, "bot:"+*u.botID)
	}
	return keys
}
