//go:build !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package gitrepo

import "os"

func openGitReadOnly(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}
