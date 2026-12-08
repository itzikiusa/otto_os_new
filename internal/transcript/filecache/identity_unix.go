//go:build unix

package filecache

import (
	"os"
	"reflect"
	"syscall"
)

func setIdentity(s *fileStamp, m os.FileInfo) {
	v := m.Sys().(*syscall.Stat_t)
	s.Device = uint64(v.Dev)
	s.Inode = v.Ino
	r := reflect.ValueOf(v).Elem()
	ct := r.FieldByName("Ctim")
	if !ct.IsValid() {
		ct = r.FieldByName("Ctimespec")
	}
	if ct.IsValid() {
		s.CTime = ct.FieldByName("Sec").Int()
		s.Nanos = ct.FieldByName("Nsec").Int()
	}
}
func sameFile(a, b fileStamp) bool { return a.Device == b.Device && a.Inode == b.Inode }
