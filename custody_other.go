//go:build !linux

package main

import "errors"

func readOnlyVolume(path string) bool { return false }
func protectProcess() error {
	return errors.New("protected provider mode requires a measured Linux SEV-SNP guest")
}
