//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package gitrepo

import (
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/d0d0-the-bird/code-browser/internal/workspace"
	"golang.org/x/sys/unix"
)

func TestGitDiffReadsDoNotBlockOnFIFO(t *testing.T) {
	root := t.TempDir()
	if err := unix.Mkfifo(filepath.Join(root, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 2)
	go func() {
		_, err := (&nativeBackend{root: root}).untrackedDiff("pipe")
		done <- err
	}()
	go func() {
		_, _, _, _, err := readWorkingFile(root, "pipe")
		done <- err
	}()
	for range 2 {
		select {
		case err := <-done:
			var apiErr *workspace.APIError
			if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "not_file" {
				t.Fatalf("error = %v, want not_file", err)
			}
		case <-time.After(time.Second):
			t.Fatal("Git diff read blocked on FIFO")
		}
	}
}
