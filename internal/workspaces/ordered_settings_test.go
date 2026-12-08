package workspaces

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"strings"
	"sync"
	"testing"
)

func TestOrderedSettingsKeepsPositionsAndMaterializesSourceNumbersOnce(t *testing.T) {
	r, s, user := fixture(t)
	ctx := context.Background()
	w := newWorkspace(t, r, user)
	const original = `{"z":{"z":1,"a":2},"config":{},"a":3,"f":1000000000000000.1,"u":18446744073709551615}`
	if _, e := s.Writer.Exec(`UPDATE workspaces SET settings_json=? WHERE id=?`, original, w.ID); e != nil {
		t.Fatal(e)
	}
	result, e := r.EditSettingsOrdered(ctx, w.ID, func(v *any) any {
		o := (*v).(*orderedjson.Object)
		f, _ := o.Get("f")
		if _, ok := f.(float64); !ok || math.Float64bits(f.(float64)) != 0x430c6bf526340000 {
			t.Fatalf("source parsedfloat bits %T %v", f, f)
		}
		u, _ := o.Get("u")
		if u != json.Number("18446744073709551615") {
			t.Fatal(u)
		}
		cfg := orderedjson.New()
		cfg.Set("enabled", true)
		o.Set("config", cfg)
		return "owned result"
	})
	if e != nil || result != "owned result" {
		t.Fatal(result, e)
	}
	var saved string
	if e := s.Reader.QueryRow(`SELECT settings_json FROM workspaces WHERE id=?`, w.ID).Scan(&saved); e != nil {
		t.Fatal(e)
	}
	if !strings.HasPrefix(saved, `{"z":{"z":1,"a":2},"config":{"enabled":true},"a":3,`) || !strings.Contains(saved, `"f":1000000000000000.0`) || !strings.Contains(saved, `"u":18446744073709551615`) {
		t.Fatal(saved)
	}
	// A second edit must not feed a materialized f64 through source decimal
	// normalization again. The scalar remains the same bits in the callback.
	_, e = r.EditSettingsOrdered(ctx, w.ID, func(v *any) any {
		o := (*v).(*orderedjson.Object)
		f, _ := o.Get("f")
		if math.Float64bits(f.(float64)) != 0x430c6bf526340000 {
			t.Fatal(f)
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
}
func TestOrderedSettingsSharesAtomicAdmissionAndPanicRollback(t *testing.T) {
	r, s, user := fixture(t)
	ctx := context.Background()
	w := newWorkspace(t, r, user)
	var wg sync.WaitGroup
	failures := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			result, e := r.EditSettingsOrdered(ctx, w.ID, func(v *any) any { (*v).(*orderedjson.Object).Set(fmt.Sprint(i), i); return i })
			if e == nil && result != i {
				e = fmt.Errorf("callback result %v", result)
			}
			failures <- e
		}(i)
	}
	wg.Wait()
	close(failures)
	for e := range failures {
		if e != nil {
			t.Fatal(e)
		}
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic swallowed")
			}
		}()
		_, _ = r.EditSettingsOrdered(ctx, w.ID, func(v *any) any { (*v).(*orderedjson.Object).Set("leak", true); panic("owned abort") })
	}()
	var raw string
	if e := s.Reader.QueryRow(`SELECT settings_json FROM workspaces WHERE id=?`, w.ID).Scan(&raw); e != nil {
		t.Fatal(e)
	}
	value, e := orderedjson.Decode([]byte(raw))
	if e != nil || value.(*orderedjson.Object).Len() != 8 {
		t.Fatal(raw, e)
	}
	if _, present := value.(*orderedjson.Object).Get("leak"); present {
		t.Fatal("panic committed")
	}
	_, e = r.EditSettingsOrdered(ctx, "missing", func(*any) any { t.Fatal("called for missing workspace"); return nil })
	problem(t, e, core.NotFound, "workspace settings")
}
