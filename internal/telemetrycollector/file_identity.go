package telemetrycollector

import (
	"os"
	"reflect"
	"sync"
)

type collectorFileIdentity [7]int64

var verifiedBinary struct {
	sync.Mutex
	key    *collectorFileIdentity
	digest string
}

func collectorFileKey(path string) *collectorFileIdentity {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	stat := reflect.ValueOf(info.Sys())
	if stat.Kind() != reflect.Pointer || stat.IsNil() {
		return nil
	}
	stat = stat.Elem()
	read := func(v reflect.Value) (int64, bool) {
		if !v.IsValid() {
			return 0, false
		}
		switch v.Kind() {
		case reflect.Int, reflect.Int32, reflect.Int64:
			return v.Int(), true
		case reflect.Uint, reflect.Uint32, reflect.Uint64:
			return int64(v.Uint()), true
		}
		return 0, false
	}
	dev, ok := read(stat.FieldByName("Dev"))
	if !ok {
		return nil
	}
	ino, ok := read(stat.FieldByName("Ino"))
	if !ok {
		return nil
	}
	mt, ct := stat.FieldByName("Mtim"), stat.FieldByName("Ctim")
	if !mt.IsValid() {
		mt = stat.FieldByName("Mtimespec")
	}
	if !ct.IsValid() {
		ct = stat.FieldByName("Ctimespec")
	}
	if !mt.IsValid() || !ct.IsValid() {
		return nil
	}
	ms, ok := read(mt.FieldByName("Sec"))
	if !ok {
		return nil
	}
	mn, ok := read(mt.FieldByName("Nsec"))
	if !ok {
		return nil
	}
	cs, ok := read(ct.FieldByName("Sec"))
	if !ok {
		return nil
	}
	cn, ok := read(ct.FieldByName("Nsec"))
	if !ok {
		return nil
	}
	return &collectorFileIdentity{dev, ino, info.Size(), ms, mn, cs, cn}
}
func verifiedDigest(key *collectorFileIdentity) (string, bool) {
	if key == nil {
		return "", false
	}
	verifiedBinary.Lock()
	defer verifiedBinary.Unlock()
	if verifiedBinary.key == nil || *verifiedBinary.key != *key {
		return "", false
	}
	return verifiedBinary.digest, true
}
func rememberDigest(key *collectorFileIdentity, digest string) {
	if key == nil {
		return
	}
	verifiedBinary.Lock()
	defer verifiedBinary.Unlock()
	owned := *key
	verifiedBinary.key = &owned
	verifiedBinary.digest = digest
}
