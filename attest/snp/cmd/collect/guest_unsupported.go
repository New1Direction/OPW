//go:build !linux || !amd64

package main

func guestReport([64]byte) ([]byte, error) { return nil, unsupported }
