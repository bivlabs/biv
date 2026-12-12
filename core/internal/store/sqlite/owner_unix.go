//go:build unix

package sqlite

import (
	"io/fs"
	"os"
	"syscall"
)

func privatelyOwned(fi fs.FileInfo) bool {
	stat, ok := fi.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && (fi.IsDir() || stat.Nlink == 1)
}
