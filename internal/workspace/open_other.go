//go:build !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package workspace

import (
	"io/fs"
	"os"
)

func openReadOnly(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}

func openReadOnlyNoFollow(root *os.Root, name string) (*os.File, error) {
	metadata, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if metadata.Mode()&fs.ModeSymlink != 0 {
		return nil, fs.ErrInvalid
	}
	return root.Open(name)
}
