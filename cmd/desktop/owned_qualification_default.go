//go:build !otto_owned_qualification || !darwin || !cgo

package main

func validateOwnedQualification(developmentOptions) error { return nil }
func ownedDevelopmentResult(e error) error                { return e }
