//go:build unix

package credits

import (
	"errors"
	"os"
	"syscall"
)

func privateFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, mode)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil {
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 {
			err = errors.New("credit ledger requires a private owner-only regular file")
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
