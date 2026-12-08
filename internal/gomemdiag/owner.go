package gomemdiag

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"sync"
	"time"
)

const sampleLimit = 37
const sampleInterval = 5 * time.Second

// Record contains only numeric accounting, self-process observation metadata,
// and fixed enums. SelfPID is not a process selector or authority capability.
type Record struct {
	Schema     int     `json:"schema"`
	Role       string  `json:"role"`
	SelfPID    int     `json:"self_pid"`
	Sequence   uint64  `json:"sequence"`
	UnixNano   int64   `json:"unix_nano"`
	Phase      string  `json:"phase"`
	Reason     string  `json:"reason,omitempty"`
	Memory     *Memory `json:"memory,omitempty"`
	ClickHouse *Extra  `json:"clickhouse,omitempty"`
}
type Owner struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error
	path   string
	once   sync.Once
}

func (o *Owner) Path() string {
	if o == nil {
		return ""
	}
	return o.path
}
func (o *Owner) Close() error {
	if o == nil {
		return nil
	}
	o.once.Do(o.cancel)
	<-o.done
	return o.err
}

// Start is explicit; wrappers call it only in the diagnostic-tag build after
// actual host/profile validation. No init sampler or public debug endpoint.
func Start(parent context.Context, role, dataDir string, extra func(context.Context) Extra) (*Owner, error) {
	if parent == nil {
		return nil, errors.New("diagnostic lifetime required")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	if role != "desktop" && role != "daemon" {
		return nil, errors.New("invalid diagnostic role")
	}
	file, e := openPrivate(dataDir, role)
	if e != nil {
		return nil, e
	}
	ticker := time.NewTicker(sampleInterval)
	o, e := startOwner(parent, role, file, ticker.C, time.Now, runtime.ReadMemStats, extra, ticker.Stop)
	if e != nil {
		ticker.Stop()
		file.Close()
		return nil, e
	}
	o.path = file.Name()
	return o, nil
}
func startInjected(parent context.Context, role string, out io.WriteCloser, ticks <-chan time.Time, now func() time.Time, read func(*runtime.MemStats), extra func(context.Context) Extra) (*Owner, error) {
	return startOwner(parent, role, out, ticks, now, read, extra, func() {})
}
func startOwner(parent context.Context, role string, out io.WriteCloser, ticks <-chan time.Time, now func() time.Time, read func(*runtime.MemStats), extra func(context.Context) Extra, stop func()) (*Owner, error) {
	if parent == nil || out == nil || ticks == nil || now == nil || read == nil || (role != "desktop" && role != "daemon") {
		return nil, errors.New("complete diagnostic owner required")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	o := &Owner{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(o.done)
		defer cancel()
		defer stop()
		encoder := json.NewEncoder(out)
		reason := "limit"
		var sequence uint64
		for i := 0; i < sampleLimit; i++ {
			if i > 0 {
				select {
				case <-ctx.Done():
					reason = "closed"
					goto finished
				case _, ok := <-ticks:
					if !ok {
						reason = "ticks_closed"
						goto finished
					}
				}
			}
			var stats runtime.MemStats
			read(&stats)
			memory, e := Project(stats)
			if e != nil {
				o.err = e
				reason = "invalid_counters"
				break
			}
			sequence++
			record := Record{Schema: 1, Role: role, SelfPID: os.Getpid(), Sequence: sequence, UnixNano: now().UnixNano(), Phase: "sample", Memory: &memory}
			if extra != nil {
				queryCtx, queryCancel := context.WithTimeout(ctx, 2*time.Second)
				value := extra(queryCtx)
				queryCancel()
				record.ClickHouse = &value
			}
			if e = encoder.Encode(record); e != nil {
				o.err = errors.New("diagnostic write failed")
				reason = "write_failed"
				break
			}
		}
	finished:
		if o.err == nil {
			if e := encoder.Encode(Record{Schema: 1, Role: role, SelfPID: os.Getpid(), Sequence: sequence, UnixNano: now().UnixNano(), Phase: "complete", Reason: reason}); e != nil {
				o.err = errors.New("diagnostic terminal write failed")
			}
		}
		if e := out.Close(); e != nil {
			o.err = errors.Join(o.err, errors.New("diagnostic close failed"))
		}
	}()
	return o, nil
}
