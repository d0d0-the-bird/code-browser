package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/d0d0-the-bird/code-browser/internal/gitrepo"
)

func main() {
	check := flag.Bool("check", false, "check the Go backend without starting a server")
	flag.Parse()

	if !*check {
		fmt.Fprintln(os.Stderr, "the Go HTTP server is not implemented yet; use --check")
		os.Exit(2)
	}
	if flag.NArg() > 1 {
		fmt.Fprintln(os.Stderr, "usage: code-browser [--check] [root]")
		os.Exit(2)
	}

	root := "."
	if flag.NArg() == 1 {
		root = flag.Arg(0)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	rootInfo, err := os.Stat(absRoot)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if !rootInfo.IsDir() {
		fmt.Fprintf(os.Stderr, "root is not a directory: %s\n", absRoot)
		os.Exit(1)
	}

	repository, err := gitrepo.Open(absRoot)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	info, err := repository.Info(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	branch := "none"
	if info.Branch != nil {
		branch = *info.Branch
	}
	fmt.Printf("Code browser Go backend OK. Root: %s Git backend: %s Branch: %s\n", absRoot, info.Backend, branch)
}
