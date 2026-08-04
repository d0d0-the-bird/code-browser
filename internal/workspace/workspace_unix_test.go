//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package workspace

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestSpecialFilesDoNotBlock(t *testing.T) {
	workspace, root := newTestWorkspace(t)
	if err := unix.Mkfifo(filepath.Join(root, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := workspace.File("pipe")
		done <- err
	}()
	select {
	case err := <-done:
		assertAPIError(t, err, http.StatusBadRequest, "not_file")
	case <-time.After(time.Second):
		t.Fatal("opening a FIFO blocked")
	}

	result, err := workspace.Search(context.Background(), "anything", SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 0 {
		t.Fatalf("FIFO search results = %#v", result.Results)
	}
}
