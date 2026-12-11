package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	backupchangelog "github.com/openact/appMirror/internal"
	"github.com/openact/kit/cli"
)

func main() {
	runFlag := flag.String("run", "", "backup job row ID; empty runs all jobs")
	nameFlag := flag.String("name", "", "archive label used for .log folders")
	commonFlags := cli.RegisterCommonFlagsWithOptions(cli.CommonFlagOptions{
		InputDir:  true,
		OutputDir: true,
	})
	flag.Parse()

	paths, err := resolveAppMirrorPaths(commonFlags)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	configPath := filepath.Join(paths.InputDir, "runsettings", "runsettings.yaml")
	outputOverride := ""
	if cli.FlagWasSet("output-dir") {
		outputOverride = paths.OutputDir
	}
	if err := backupchangelog.Run(configPath, outputOverride, *runFlag, *nameFlag); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

type appMirrorPaths struct {
	InputDir  string
	OutputDir string
}

func resolveAppMirrorPaths(flags *cli.CommonFlags) (*appMirrorPaths, error) {
	appRoot, err := appMirrorRoot()
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(flags.InputDir) {
		flags.InputDir = filepath.Join(appRoot, flags.InputDir)
	}
	if !cli.FlagWasSet("output-dir") {
		flags.OutputDir = filepath.Join(appRoot, "output")
	} else if flags.OutputDir != "" && !filepath.IsAbs(flags.OutputDir) {
		flags.OutputDir = filepath.Join(appRoot, flags.OutputDir)
	}
	inputDir, err := filepath.Abs(flags.InputDir)
	if err != nil {
		return nil, fmt.Errorf("resolve input directory: %w", err)
	}
	outputDir, err := filepath.Abs(flags.OutputDir)
	if err != nil {
		return nil, fmt.Errorf("resolve output directory: %w", err)
	}
	return &appMirrorPaths{
		InputDir:  filepath.Clean(inputDir),
		OutputDir: filepath.Clean(outputDir),
	}, nil
}

func appMirrorRoot() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	executable = filepath.Clean(executable)
	if !strings.Contains(filepath.ToSlash(executable), "go-build") {
		return filepath.Dir(executable), nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	wd = filepath.Clean(wd)
	if strings.EqualFold(filepath.Base(wd), "input") {
		return filepath.Dir(wd), nil
	}
	return wd, nil
}
