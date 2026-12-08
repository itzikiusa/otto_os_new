//go:build !unix

package main

import "errors"

func supportsLocalDAP(string) bool { return false }

func runLocalDAP([]string) error {
	return errors.New("local debug worker requires Unix process supervision")
}
