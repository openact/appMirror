package main

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openact/kit/cli"
)

func TestAppMirrorRootMovesOutOfInputInDev(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(root, "input")
	if err := os.MkdirAll(input, 0o755); err != nil {
		t.Fatal(err)
	}

	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(input); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(original)
	})

	got, err := appMirrorRoot()
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(filepath.ToSlash(executable), "go-build") {
		if got != root {
			t.Fatalf("app root = %q, want %q", got, root)
		}
	}
}

func TestResolvePathsDoesNotCreateOutput(t *testing.T) {
	root := t.TempDir()
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(original) })

	oldOutput := flag.CommandLine
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	t.Cleanup(func() { flag.CommandLine = oldOutput })
	flags := &cli.CommonFlags{
		InputDir:  filepath.Join(root, "input"),
		OutputDir: filepath.Join(root, "unused-output"),
	}
	paths, err := resolveAppMirrorPaths(flags)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(paths.OutputDir); !os.IsNotExist(err) {
		t.Fatalf("output directory was created: %v", err)
	}
}
