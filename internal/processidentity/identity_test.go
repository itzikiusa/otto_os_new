package processidentity

import (
	"context"
	"errors"
	"reflect"
	"syscall"
	"testing"
)

type fixtureReader struct {
	states         []*Basic
	reads, signals int
	argv           []string
}

func (f *fixtureReader) list(context.Context) ([]Basic, error) { return []Basic{}, nil }
func (f *fixtureReader) basic(context.Context, PID) (*Basic, error) {
	i := f.reads
	f.reads++
	if i >= len(f.states) {
		i = len(f.states) - 1
	}
	return f.states[i], nil
}
func (f *fixtureReader) args(context.Context, PID) ([]string, error) { return f.argv, nil }
func (f *fixtureReader) signal(PID, syscall.Signal) error            { f.signals++; return nil }
func TestArgumentsAndSignalRequireExactIncarnation(t *testing.T) {
	b := Birth{100, 42}
	original := &Basic{PID: 7, Birth: b}
	changed := &Basic{PID: 7, Birth: Birth{100, 43}}
	for _, states := range [][]*Basic{{changed}, {original, changed}} {
		r := &fixtureReader{states: states, argv: []string{"owned", "--config", "/private/config"}}
		p := &Inspector{reader: r}
		if _, err := p.Arguments(context.Background(), 7, b); !errors.Is(err, ErrChanged) {
			t.Fatal(err)
		}
	}
	r := &fixtureReader{states: []*Basic{changed}}
	p := &Inspector{reader: r}
	if ok, err := p.Signal(context.Background(), 7, b, syscall.SIGKILL); ok || err != nil || r.signals != 0 {
		t.Fatal(ok, err, r.signals)
	}
	r = &fixtureReader{states: []*Basic{original}}
	p = &Inspector{reader: r}
	args, err := p.Arguments(context.Background(), 7, b)
	if err != nil || !reflect.DeepEqual(args, r.argv) {
		t.Fatal(args, err)
	}
	if ok, err := p.Signal(context.Background(), 7, b, syscall.SIGTERM); !ok || err != nil || r.signals != 1 {
		t.Fatal(ok, err, r.signals)
	}
}
func TestProcArgsDecodeStopsAtArgcAndNeverReturnsEnvironment(t *testing.T) {
	raw := []byte{3, 0, 0, 0}
	raw = append(raw, []byte("/owned/bin\x00\x00owned\x00--config\x00/private/config\x00SECRET=value\x00")...)
	got, err := parseDarwinArgs(raw)
	if err != nil || !reflect.DeepEqual(got, []string{"owned", "--config", "/private/config"}) {
		t.Fatal(got, err)
	}
	for _, raw := range [][]byte{{}, {255, 255, 255, 127}, []byte("\x02\x00\x00\x00/exe\x00\x00one\x00unterminated")} {
		if _, err := parseDarwinArgs(raw); err == nil {
			t.Fatal("truncated native argv accepted")
		}
	}
}
