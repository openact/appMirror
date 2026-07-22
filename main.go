package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	backupchangelog "github.com/openact/appMirror/internal"
	"github.com/openact/kit/cli"
)

func main() {
	runFlag := flag.String("run", "", "backup job row ID; empty runs all jobs")
	nameFlag := flag.String("name", "", "archive label used for .log folders")
	commonFlags := cli.RegisterCommonFlags()
	flag.Parse()

	configPath := filepath.Join(commonFlags.InputDir, "runsettings", "runsettings.yaml")
	if err := backupchangelog.Run(configPath, commonFlags.OutputDir, *runFlag, *nameFlag); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
