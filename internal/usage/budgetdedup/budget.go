// Package budgetdedup implements the source budget sampler's in-memory edges
// and completed-check stamps, without a database or engine dependency.
package budgetdedup

import (
	"sync"
	"time"
)

type BudgetSignal uint8

const (
	Exceeded BudgetSignal = iota
	Recovered
	NoChange
)

type calendarDay struct {
	year  int
	month time.Month
	day   int
}
type Stamp struct {
	usageGen   uint64
	config     string
	local, utc calendarDay
}
type BudgetCheckStamp = Stamp

func At(usageGen uint64, config string, now time.Time) Stamp {
	ly, lm, ld := now.In(time.Local).Date()
	uy, um, ud := now.UTC().Date()
	return Stamp{usageGen, config, calendarDay{ly, lm, ld}, calendarDay{uy, um, ud}}
}
func Now(usageGen uint64, config string) Stamp { return At(usageGen, config, time.Now()) }

type BudgetDedup struct {
	mu      sync.Mutex
	alerted map[string]struct{}
	checked *Stamp
}

func New() *BudgetDedup { return &BudgetDedup{} }
func (d *BudgetDedup) Apply(scope, key string, exceeded bool) BudgetSignal {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry := scope + ":" + key
	_, already := d.alerted[entry]
	if exceeded {
		if already {
			return NoChange
		}
		if d.alerted == nil {
			d.alerted = map[string]struct{}{}
		}
		d.alerted[entry] = struct{}{}
		return Exceeded
	}
	if already {
		delete(d.alerted, entry)
		return Recovered
	}
	return NoChange
}
func (d *BudgetDedup) IsAlerted(scope, key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.alerted[scope+":"+key]
	return ok
}
func (d *BudgetDedup) Clear() { d.mu.Lock(); defer d.mu.Unlock(); clear(d.alerted); d.checked = nil }
func (d *BudgetDedup) UnchangedSinceLastCheck(stamp Stamp) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.checked != nil && *d.checked == stamp
}
func (d *BudgetDedup) MarkChecked(stamp Stamp) { d.mu.Lock(); defer d.mu.Unlock(); d.checked = &stamp }
