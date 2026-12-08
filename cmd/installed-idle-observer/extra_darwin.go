//go:build darwin && cgo && otto_installed_idle

package main

/*
#include <libproc.h>
#include <sys/resource.h>
#include <stdint.h>
static int idle_extra(uint32_t pid,uint64_t *footprint,uint64_t *read,uint64_t *written){struct rusage_info_v2 r={0};if(proc_pid_rusage((int)pid,RUSAGE_INFO_V2,(rusage_info_t*)&r)!=0)return -1;*footprint=r.ri_phys_footprint;*read=r.ri_diskio_bytesread;*written=r.ri_diskio_byteswritten;return 0;}
*/
import "C"
import (
	"context"
	"errors"
	"otto/internal/idleprobe"
	"otto/internal/processidentity"
)

type nativeExtras struct{}

func (nativeExtras) Read(ctx context.Context, b processidentity.Basic) (idleprobe.Extra, error) {
	if e := ctx.Err(); e != nil {
		return idleprobe.Extra{}, e
	}
	var f, r, w C.uint64_t
	if C.idle_extra(C.uint32_t(b.PID), &f, &r, &w) != 0 {
		return idleprobe.Extra{}, errors.New("selected process rusage unavailable")
	}
	return idleprobe.Extra{PhysicalFootprint: uint64(f), ReadBytes: uint64(r), WriteBytes: uint64(w)}, nil
}
