package ownedchild

import (
	"errors"
	"io"
	"reflect"
	"testing"
)

func TestInheritedConfigurationPrecedesEitherWrapper(t *testing.T) {
	var calls []int
	var wrapped bool
	got, e := prepareInherited(31, 32, func(fd int) error { calls = append(calls, fd); return nil }, func(r, w int) (io.ReadWriteCloser, error) {
		wrapped = true
		if !reflect.DeepEqual(calls, []int{31, 32}) || r != 31 || w != 32 {
			t.Fatal("file wrapper before both nonblocking configurations")
		}
		return nil, nil
	})
	if e != nil || got != nil || !wrapped {
		t.Fatalf("%v wrapped%v", e, wrapped)
	}
}
func TestInheritedConfigurationFailureNeverAdoptsBlockingFile(t *testing.T) {
	for _, failed := range []int{31, 32} {
		sentinel := errors.New("fcntl failed")
		wrapped := false
		_, e := prepareInherited(31, 32, func(fd int) error {
			if fd == failed {
				return sentinel
			}
			return nil
		}, func(int, int) (io.ReadWriteCloser, error) { wrapped = true; return nil, nil })
		if !errors.Is(e, sentinel) || wrapped {
			t.Fatalf("fd%d %v wrapped%v", failed, e, wrapped)
		}
	}
}
