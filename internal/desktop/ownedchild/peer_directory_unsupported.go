//go:build !darwin && !linux

package ownedchild

import "errors"

func NewPeerDirectory() (string, error) {
	return "", errors.New("owned Unix peer directory is unsupported on this platform")
}
