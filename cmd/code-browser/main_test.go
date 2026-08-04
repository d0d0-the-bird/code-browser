package main

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

func TestParseOptionsAllowsFlagsAroundRoot(t *testing.T) {
	options, err := parseOptions([]string{"--host", "0.0.0.0", "/tmp/project", "--port=0", "--no-open"})
	if err != nil {
		t.Fatal(err)
	}
	if options.root != "/tmp/project" || options.host != "0.0.0.0" || options.port != 0 || !options.noOpen {
		t.Fatalf("options = %#v", options)
	}
}

func TestParseOptionsSupportsRootAfterTerminator(t *testing.T) {
	options, err := parseOptions([]string{"--no-open", "--", "-project"})
	if err != nil {
		t.Fatal(err)
	}
	if options.root != "-project" || !options.noOpen {
		t.Fatalf("options = %#v", options)
	}
}

func TestParseOptionsSupportsNativeGit(t *testing.T) {
	options, err := parseOptions([]string{"--native-git", "--check"})
	if err != nil {
		t.Fatal(err)
	}
	if !options.nativeGit || !options.check {
		t.Fatalf("options = %#v", options)
	}
}

func TestParseOptionsRejectsInvalidInput(t *testing.T) {
	for _, arguments := range [][]string{{"one", "two"}, {"--port", "nope"}, {"--unknown"}} {
		if _, err := parseOptions(arguments); err == nil {
			t.Errorf("parseOptions(%q) succeeded", arguments)
		}
	}
}

func TestCheckMode(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	status := run([]string{t.TempDir(), "--check"}, &stdout, &stderr)
	if status != 0 || stderr.Len() != 0 || !strings.Contains(stdout.String(), "Code browser Go backend OK") || !strings.Contains(stdout.String(), "Git backend: go-git") {
		t.Fatalf("status=%d stdout=%q stderr=%q", status, stdout.String(), stderr.String())
	}
}

func TestCheckModeCanPreferNativeGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("native Git is not available")
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	status := run([]string{t.TempDir(), "--native-git", "--check"}, &stdout, &stderr)
	if status != 0 || stderr.Len() != 0 || !strings.Contains(stdout.String(), "Git backend: native") {
		t.Fatalf("status=%d stdout=%q stderr=%q", status, stdout.String(), stderr.String())
	}
}

func TestNativeGitPreferenceFallsBack(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	status := run([]string{t.TempDir(), "--native-git", "--check"}, &stdout, &stderr)
	if status != 0 || stderr.Len() != 0 || !strings.Contains(stdout.String(), "Git backend: go-git") {
		t.Fatalf("status=%d stdout=%q stderr=%q", status, stdout.String(), stderr.String())
	}
}
