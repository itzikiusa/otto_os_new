package transcript

import (
	"fmt"
	"unicode/utf8"
)

type subUsage struct {
	usage rawBotUsage
	hash  *string
}

func parseCheckpointUsage(raw []byte) (*rawBotUsage, *string) {
	var usage *rawBotUsage
	var hash *string
	eachProto(raw, func(f protoField) {
		if f.kind != 2 {
			return
		}
		switch f.number {
		case 2:
			usage = parseBotUsage(f.data)
		case 4:
			if text := protoText(f.data); text != nil {
				hash = text
			}
		}
	})
	return usage, hash
}
func parseChatModelMetadata(rowIndex int64, raw []byte, fallback **string, candidates *[]usageCandidate) {
	var enum uint64
	var named, kvModel, requestID *string
	var timestamp *int64
	var main *rawBotUsage
	subs := []subUsage{}
	eachProto(raw, func(f protoField) {
		if f.number == 3 && f.kind == 0 {
			enum = f.value
			return
		}
		if f.kind != 2 {
			return
		}
		switch f.number {
		case 4:
			if usage := parseBotUsage(f.data); usage != nil {
				main = usage
			}
		case 9:
			eachProto(f.data, func(child protoField) {
				if child.number == 4 && child.kind == 2 {
					if ts := parseProtoTimestampMS(child.data); ts != nil {
						timestamp = ts
					}
				}
			})
		case 17:
			usage, hash := parseCheckpointUsage(f.data)
			if usage != nil {
				subs = append(subs, subUsage{*usage, hash})
			}
		case 19:
			if utf8.Valid(f.data) {
				if normalized := NormalizeAgyModel(string(f.data)); normalized != nil {
					named = normalized
				}
			}
		case 20:
			var key, value *string
			eachProto(f.data, func(child protoField) {
				if child.kind != 2 {
					return
				}
				switch child.number {
				case 1:
					if utf8.Valid(child.data) {
						text := string(child.data)
						key = &text
					} else {
						key = nil
					}
				case 2:
					if utf8.Valid(child.data) {
						text := string(child.data)
						value = &text
					} else {
						value = nil
					}
				}
			})
			if key != nil && value != nil {
				switch trim(*key) {
				case "model_enum":
					kvModel = NormalizeAgyModel(*value)
				case "request_id":
					if text := nonempty(trim(*value)); text != nil {
						requestID = text
					}
				}
			}
		}
	})
	rowModel := NormalizeAgyModelEnum(enum)
	if rowModel == nil {
		rowModel = kvModel
	}
	if rowModel == nil {
		rowModel = named
	}
	if *fallback == nil {
		*fallback = copyPtr(named)
		if *fallback == nil {
			*fallback = copyPtr(rowModel)
		}
	}
	if main != nil {
		keys := main.baseKeys()
		if requestID != nil {
			keys = append(keys, "req:"+*requestID)
		}
		*candidates = append(*candidates, candidateFrom(*main, fmt.Sprintf("gen:%d:f4", rowIndex), timestamp, rowModel, keys))
	}
	for index, sub := range subs {
		keys := sub.usage.baseKeys()
		if sub.hash != nil {
			keys = append(keys, "hash:"+*sub.hash)
		}
		*candidates = append(*candidates, candidateFrom(sub.usage, fmt.Sprintf("gen:%d:f17:%d", rowIndex, index), timestamp, rowModel, keys))
	}
}
func parseStepMetadata(index int64, raw []byte, fallback *string, firstStep **int64, candidates *[]usageCandidate) {
	var t8, t1 *int64
	var main *rawBotUsage
	subs := []subUsage{}
	eachProto(raw, func(f protoField) {
		if f.kind != 2 {
			return
		}
		switch f.number {
		case 1:
			if t1 == nil {
				t1 = parseProtoTimestampMS(f.data)
			}
		case 8:
			if t8 == nil {
				t8 = parseProtoTimestampMS(f.data)
			}
		case 9:
			if usage := parseBotUsage(f.data); usage != nil {
				main = usage
			}
		case 28:
			usage, hash := parseCheckpointUsage(f.data)
			if usage != nil {
				subs = append(subs, subUsage{*usage, hash})
			}
		}
	})
	timestamp := t8
	if timestamp == nil {
		timestamp = t1
	}
	if *firstStep == nil && timestamp != nil {
		*firstStep = copyPtr(timestamp)
	}
	if main != nil {
		*candidates = append(*candidates, candidateFrom(*main, fmt.Sprintf("step:%d:f9", index), timestamp, fallback, main.baseKeys()))
	}
	for i, sub := range subs {
		keys := sub.usage.baseKeys()
		if sub.hash != nil {
			keys = append(keys, "hash:"+*sub.hash)
		}
		*candidates = append(*candidates, candidateFrom(sub.usage, fmt.Sprintf("step:%d:f28:%d", index, i), timestamp, fallback, keys))
	}
}
