//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package gitrepo

import (
	"os"

	"golang.org/x/sys/unix"
)

func openGitReadOnly(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK, 0)
}
