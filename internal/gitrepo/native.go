package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

const gitTimeout = 20 * time.Second

type nativeBackend struct {
	gitPath string
	root    string
}

func (b *nativeBackend) info(ctx context.Context) (Info, error) {
	inside, err := b.run(ctx, "rev-parse", "--is-inside-work-tree")
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return Info{}, err
	}
	if err != nil || strings.TrimSpace(inside) != "true" {
		return Info{Backend: BackendNative}, nil
	}

	branch, err := b.run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		shortHash, hashErr := b.run(ctx, "rev-parse", "--short", "HEAD")
		if hashErr == nil && strings.TrimSpace(shortHash) != "" {
			branch = "detached@" + strings.TrimSpace(shortHash)
		} else {
			branch = "HEAD"
		}
	}
	branch = strings.TrimSpace(branch)

	return Info{IsGit: true, Backend: BackendNative, Branch: &branch}, nil
}

func (b *nativeBackend) run(ctx context.Context, args ...string) (string, error) {
	commandCtx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	baseArgs := []string{
		"--literal-pathspecs",
		"-c", "core.quotepath=false",
		"-c", "color.ui=false",
		"-c", "core.fsmonitor=false",
		"-C", b.root,
	}
	cmd := exec.CommandContext(commandCtx, b.gitPath, append(baseArgs, args...)...)
	cmd.Env = nativeGitEnvironment()

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if commandCtx.Err() != nil {
			return "", commandCtx.Err()
		}
		return "", err
	}
	return stdout.String(), nil
}

func nativeGitEnvironment() []string {
	blocked := map[string]bool{
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
		"GIT_CEILING_DIRECTORIES":          true,
		"GIT_COMMON_DIR":                   true,
		"GIT_DIR":                          true,
		"GIT_DISCOVERY_ACROSS_FILESYSTEM":  true,
		"GIT_INDEX_FILE":                   true,
		"GIT_OBJECT_DIRECTORY":             true,
		"GIT_WORK_TREE":                    true,
	}

	environment := make([]string, 0, len(os.Environ())+3)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !blocked[key] {
			environment = append(environment, entry)
		}
	}
	return append(environment, "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C", "LANG=C")
}
