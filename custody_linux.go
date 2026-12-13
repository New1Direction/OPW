//go:build linux

package main

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
)

func readOnlyVolume(path string) bool {
	var fs unix.Statfs_t
	return unix.Statfs(path, &fs) == nil && fs.Flags&unix.ST_RDONLY != 0
}

// This is process hardening only. The external verifier checks the guest
// measurement and device reports. A local device file is never evidence.
func protectProcess() error {
	st, e := os.Stat("/dev/sev-guest")
	if e != nil || st.Mode()&os.ModeCharDevice == 0 {
		return errors.New("protected mode requires a Linux SNP guest device")
	}
	if unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}) != nil || unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) != nil || unix.Mlockall(unix.MCL_CURRENT|unix.MCL_FUTURE|unix.MCL_ONFAULT) != nil {
		return errors.New("failed to disable dumps and lock key-bearing process memory")
	}
	return nil
}
