// Package gomemdiag is a private diagnostic observer. It changes no GC policy,
// process lifetime, native admission, query setting, or feature configuration.
package gomemdiag

import (
	"errors"
	"runtime"
)

type Memory struct {
	HeapAlloc          uint64 `json:"heap_alloc"`
	HeapInuse          uint64 `json:"heap_inuse"`
	HeapIdle           uint64 `json:"heap_idle"`
	HeapReleased       uint64 `json:"heap_released"`
	Sys                uint64 `json:"sys"`
	StackInuse         uint64 `json:"stack_inuse"`
	NumGC              uint32 `json:"num_gc"`
	PauseTotalNs       uint64 `json:"pause_total_ns"`
	IdleNotReleased    uint64 `json:"idle_not_released"`
	RuntimeNotReleased uint64 `json:"runtime_not_released"`
}

// Project retains distinct runtime accounting classes. Neither derived field
// is OS RSS, physical footprint, or a promise of reclaimable physical bytes.
func Project(v runtime.MemStats) (Memory, error) {
	if v.HeapReleased > v.HeapIdle || v.HeapReleased > v.Sys {
		return Memory{}, errors.New("invalid memory counter relation")
	}
	return Memory{v.HeapAlloc, v.HeapInuse, v.HeapIdle, v.HeapReleased, v.Sys, v.StackInuse, v.NumGC, v.PauseTotalNs, v.HeapIdle - v.HeapReleased, v.Sys - v.HeapReleased}, nil
}
