//go:build unix

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func owned(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Geteuid())
}
func privateRead(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !owned(info) || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 || info.Mode().Perm()&0077 != 0 || info.Size() > 4096 {
		return nil, errors.New("use a private unlinked regular credential file (0600)")
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, errors.New("credential changed during read")
	}
	return data, nil
}
func sameCredential(a, b string) bool {
	fa, e1 := os.Stat(a)
	fb, e2 := os.Stat(b)
	return a == b || e1 == nil && e2 == nil && os.SameFile(fa, fb)
}
func syncParent(path string) error {
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
