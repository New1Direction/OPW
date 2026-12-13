//go:build linux && amd64

package main

import (
	"errors"
	"os"

	"github.com/google/go-sev-guest/client"
)

func guestReport(reportData [64]byte) ([]byte, error) {
	const path = "/dev/sev-guest"
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return nil, errors.New("missing /dev/sev-guest character device")
	}
	var device client.LinuxDevice
	if err = device.Open(path); err != nil {
		return nil, err
	}
	defer device.Close()
	// Deliberately use SNP_GET_REPORT with a fixed response size. The
	// verifier receives an independently supplied certificate chain.
	return client.GetRawReportAtVmpl(&device, reportData, 0)
}
