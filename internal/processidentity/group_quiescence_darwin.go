//go:build darwin && cgo

package processidentity

/*
#include <libproc.h>
#include <sys/proc_info.h>
#include <sys/proc.h>
#include <errno.h>
#include <stdlib.h>
#include <stdint.h>
static int otto_owned_group_list(int group, int **out, int *count) {
 errno=0;
 int needed=proc_listpids(PROC_PGRP_ONLY,(uint32_t)group,NULL,0);
 if(needed<=0)return errno?errno:EIO;
 if(needed>65536-64*(int)sizeof(int))return EOVERFLOW;
 int cap=needed+64*(int)sizeof(int);
 int *pids=calloc((size_t)cap,1);
 if(!pids)return ENOMEM;
 errno=0;
 int actual=proc_listpids(PROC_PGRP_ONLY,(uint32_t)group,pids,cap);
 if(actual<=0){int err=errno?errno:EIO;free(pids);return err;}
 if(actual>=cap || actual%(int)sizeof(int)!=0){free(pids);return EOVERFLOW;}
 *out=pids;*count=actual/(int)sizeof(int);return 0;
}
static int otto_owned_group_info(int pid, int *group, int *zombie) {
 struct proc_bsdshortinfo info={0};
 errno=0;
 // XNU proc_pidinfo requires nonzero arg to include an unreaped zombie.
 int actual=proc_pidinfo(pid,PROC_PIDT_SHORTBSDINFO,1,&info,sizeof(info));
 if(actual!=(int)sizeof(info))return errno?errno:EIO;
 if(info.pbsi_pid!=(uint32_t)pid)return EIO;
 *group=(int)info.pbsi_pgid;*zombie=info.pbsi_status==SZOMB;return 0;
}
*/
import "C"
import (
	"errors"
	"syscall"
	"unsafe"
)

func nativeOwnedGroupSnapshot(group PID) ([]ownedGroupMember, error) {
	var pids *C.int
	var count C.int
	if code := C.otto_owned_group_list(C.int(group), &pids, &count); code != 0 {
		return nil, syscall.Errno(code)
	}
	defer C.free(unsafe.Pointer(pids))
	if count <= 0 || int(count) > maxOwnedGroupMembers {
		return nil, syscall.EOVERFLOW
	}
	rows := make([]ownedGroupMember, 0, int(count))
	for _, pid := range unsafe.Slice(pids, int(count)) {
		if pid <= 0 {
			return nil, syscall.EIO
		}
		var actualGroup, zombie C.int
		if code := C.otto_owned_group_info(pid, &actualGroup, &zombie); code != 0 {
			err := syscall.Errno(code)
			if errors.Is(err, syscall.ESRCH) {
				continue
			}
			return nil, err
		}
		if actualGroup <= 0 {
			return nil, syscall.EIO
		}
		rows = append(rows, ownedGroupMember{PID: PID(pid), Group: PID(actualGroup), Zombie: zombie != 0})
	}
	return rows, nil
}
