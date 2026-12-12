//go:build !unix

package sqlite

import "io/fs"

func privatelyOwned(fs.FileInfo) bool { return false }
