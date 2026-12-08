package main

import (
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
)

func validateSelectedSelectors(args []string, directory, receiptSHA string) error {
	var dirCount, shaCount int
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		name := strings.TrimLeft(arg, "-")
		if i := strings.IndexByte(name, '='); i >= 0 {
			name = name[:i]
		}
		switch name {
		case "selected-prepared-dir":
			dirCount++
		case "selected-prepared-sha":
			shaCount++
		}
	}
	if dirCount > 1 || shaCount > 1 {
		return errors.New("selected prepared selectors may each be supplied exactly once")
	}
	if directory == "" && receiptSHA == "" && dirCount == 0 && shaCount == 0 {
		return nil
	}
	if directory == "" || receiptSHA == "" || dirCount != 1 || shaCount != 1 || !filepath.IsAbs(directory) {
		return errors.New("selected prepared directory must be absolute and paired with its exact receipt SHA256")
	}
	bytes, err := hex.DecodeString(receiptSHA)
	if err != nil || len(bytes) != 32 || receiptSHA != strings.ToLower(receiptSHA) {
		return errors.New("selected prepared receipt must be 64 lower-case hexadecimal characters")
	}
	return nil
}
