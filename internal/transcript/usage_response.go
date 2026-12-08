package transcript

type HeldResponse struct {
	Key         string     `json:"key"`
	Line        ClaudeLine `json:"line"`
	StartOffset uint64     `json:"start_offset"`
}
type countedResponse struct {
	usage     ParsedUsage
	timestamp *string
}
type ResponseFolder struct {
	cap    int
	recent map[string]countedResponse
	order  []string
}

func NewResponseFolder(capacity int) *ResponseFolder {
	if capacity < 1 {
		capacity = 1
	}
	return &ResponseFolder{cap: capacity, recent: map[string]countedResponse{}, order: []string{}}
}
func (f *ResponseFolder) Push(held **HeldResponse, line ClaudeLine, offset uint64, seen *SeenKeys, out *[]ClaudeLine) {
	if line.DedupKey == nil {
		*out = append(*out, cloneClaudeLine(line))
		return
	}
	key := *line.DedupKey
	if *held != nil {
		if (*held).Key == key {
			MergeMax(&(*held).Line, line)
			if line.Complete {
				f.Release(held, seen, out)
			}
			return
		}
		f.Release(held, seen, out)
	}
	if seen.Contains(key) {
		f.correct(key, line, out)
		return
	}
	*held = &HeldResponse{Key: key, Line: cloneClaudeLine(line), StartOffset: offset}
	if line.Complete {
		f.Release(held, seen, out)
	}
}
func (f *ResponseFolder) Release(held **HeldResponse, seen *SeenKeys, out *[]ClaudeLine) {
	if *held == nil {
		return
	}
	h := *held
	*held = nil
	if !seen.Insert(h.Key) {
		f.correct(h.Key, h.Line, out)
		return
	}
	f.Remember(h.Key, h.Line)
	*out = append(*out, cloneClaudeLine(h.Line))
}
func (f *ResponseFolder) Remember(key string, line ClaudeLine) {
	_, exists := f.recent[key]
	f.recent[key] = countedResponse{usage: line.Usage, timestamp: copyPtr(line.Timestamp)}
	if !exists {
		f.order = append(f.order, key)
		for len(f.order) > f.cap {
			old := f.order[0]
			f.order = f.order[1:]
			delete(f.recent, old)
		}
	}
}
func (f *ResponseFolder) correct(key string, line ClaudeLine, out *[]ClaudeLine) {
	counted, ok := f.recent[key]
	if !ok {
		return
	}
	u := line.Usage
	model := u.Model
	if model == "" {
		model = counted.usage.Model
	}
	delta := ParsedUsage{Model: model, Input: satSub(u.Input, counted.usage.Input), Output: satSub(u.Output, counted.usage.Output), CacheRead: satSub(u.CacheRead, counted.usage.CacheRead), CacheWrite: satSub(u.CacheWrite, counted.usage.CacheWrite)}
	if delta.Input == 0 && delta.Output == 0 && delta.CacheRead == 0 && delta.CacheWrite == 0 {
		return
	}
	counted.usage.Input = max(counted.usage.Input, u.Input)
	counted.usage.Output = max(counted.usage.Output, u.Output)
	counted.usage.CacheRead = max(counted.usage.CacheRead, u.CacheRead)
	counted.usage.CacheWrite = max(counted.usage.CacheWrite, u.CacheWrite)
	f.recent[key] = counted
	ts := copyPtr(counted.timestamp)
	if ts == nil {
		ts = copyPtr(line.Timestamp)
	}
	*out = append(*out, ClaudeLine{Usage: delta, DedupKey: copyPtr(&key), Timestamp: ts, Complete: true})
}
func MergeMax(a *ClaudeLine, b ClaudeLine) {
	a.Usage.Input = max(a.Usage.Input, b.Usage.Input)
	a.Usage.Output = max(a.Usage.Output, b.Usage.Output)
	a.Usage.CacheRead = max(a.Usage.CacheRead, b.Usage.CacheRead)
	a.Usage.CacheWrite = max(a.Usage.CacheWrite, b.Usage.CacheWrite)
	if a.Usage.Model == "" {
		a.Usage.Model = b.Usage.Model
	}
	if a.Timestamp == nil {
		a.Timestamp = copyPtr(b.Timestamp)
	}
	a.Complete = a.Complete || b.Complete
}
func cloneClaudeLine(line ClaudeLine) ClaudeLine {
	line.DedupKey = copyPtr(line.DedupKey)
	line.Timestamp = copyPtr(line.Timestamp)
	return line
}
