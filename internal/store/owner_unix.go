//go:build unix

package store

import (
	"os"
	"syscall"
)

func ownedByCaller(path string) bool {
	st, err := os.Lstat(path)
	if err != nil {
		return false
	}
	stat, ok := st.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid()
}
