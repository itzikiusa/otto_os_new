//go:build !darwin || !cgo || otto_no_fsevents

package vault

import "errors"

func startVaultNativeWatch(string, func(watchTouch, error)) (func(), error) {
	return nil, errors.New("native Vault FSEvents watcher is unavailable; using polling freshness")
}
