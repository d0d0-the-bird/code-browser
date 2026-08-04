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

type gitCommandResult struct {
	stdout   []byte
	stderr   []byte
	exitCode int
}

func (b *nativeBackend) info(ctx context.Context) (Info, error) {
	inside, err := b.execute(ctx, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return Info{}, err
	}
	if inside.exitCode != 0 || strings.TrimSpace(string(inside.stdout)) != "true" {
		return Info{Backend: BackendNative}, nil
	}

	branch, err := b.branch(ctx)
	if err != nil {
		return Info{}, err
	}

	return Info{IsGit: true, Backend: BackendNative, Branch: &branch}, nil
}

func (b *nativeBackend) execute(ctx context.Context, args ...string) (gitCommandResult, error) {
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
			if errors.Is(commandCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
				return gitCommandResult{}, &GitError{Message: "Git command timed out"}
			}
			return gitCommandResult{}, commandCtx.Err()
		}
		var exitError *exec.ExitError
		if errors.As(err, &exitError) {
			return gitCommandResult{stdout: stdout.Bytes(), stderr: stderr.Bytes(), exitCode: exitError.ExitCode()}, nil
		}
		return gitCommandResult{}, err
	}
	return gitCommandResult{stdout: stdout.Bytes(), stderr: stderr.Bytes(), exitCode: 0}, nil
}

func (b *nativeBackend) checked(ctx context.Context, allowed []int, args ...string) ([]byte, error) {
	result, err := b.execute(ctx, args...)
	if err != nil {
		return nil, err
	}
	for _, exitCode := range allowed {
		if result.exitCode == exitCode {
			return result.stdout, nil
		}
	}
	message := strings.TrimSpace(string(result.stderr))
	if message == "" {
		message = "Git command failed"
	}
	return nil, &GitError{Message: message}
}

func (b *nativeBackend) branch(ctx context.Context) (string, error) {
	result, err := b.execute(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	if result.exitCode == 0 {
		return strings.TrimSpace(string(result.stdout)), nil
	}
	result, err = b.execute(ctx, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	if result.exitCode == 0 {
		return "detached@" + strings.TrimSpace(string(result.stdout)), nil
	}
	return "HEAD", nil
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
