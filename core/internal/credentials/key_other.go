//go:build !darwin

package credentials

import "os"

func excludeFromBackup(*os.File) error { return nil }

func placeKeyFile(root *os.Root, temp string) error {
	if err := root.Link(temp, keyFileName); err != nil {
		return failure("place vault key file", err)
	}
	return failure("remove temporary vault key file", root.Remove(temp))
}
