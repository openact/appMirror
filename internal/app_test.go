package backupchangelog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	lockRoot, err := os.MkdirTemp("", "appMirror-test-locks-")
	if err != nil {
		panic(err)
	}
	original := userLockRoot
	userLockRoot = func() (string, error) { return lockRoot, nil }
	code := m.Run()
	userLockRoot = original
	_ = os.RemoveAll(lockRoot)
	os.Exit(code)
}

func TestValidateArchiveLabelRejectsUnsafeValues(t *testing.T) {
	for _, label := range []string{".", "..", "a/b", `a\b`, "CON", "nul"} {
		if _, err := validateArchiveLabel(label); err == nil {
			t.Fatalf("validateArchiveLabel(%q) succeeded", label)
		}

	}
	for _, label := range []string{"", "daily-2026", "release_1"} {
		if _, err := validateArchiveLabel(label); err != nil {
			t.Fatalf("validateArchiveLabel(%q): %v", label, err)
		}
	}
}

func TestRunSettingsParameterKeysAreCaseInsensitive(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "runsettings.yaml")
	mustWrite(t, path, "parameters:\n  MAX_DIFF_MB: 5\n  Initial_Detail: false\n")
	cfg, _, err := loadRunSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.parameterInt("max_diff_mb", 1); got != 5 {
		t.Fatalf("max_diff_mb = %d, want 5", got)
	}
	if got := cfg.parameterBool("initial_detail", true); got {
		t.Fatal("initial_detail = true, want false")
	}
}

func TestValidateJobRejectsOverlappingPaths(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	mustMkdir(t, source)
	destination := filepath.Join(source, "backup")

	_, err := validateJob(runSettings{}, root, filepath.Join(root, "output"), extractionRow{
		ID:          "1",
		Type:        jobTypeBackup,
		Source:      source,
		Destination: destination,
	})
	if err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("expected path overlap error, got %v", err)
	}
}

func TestValidateJobRejectsSymlinkedSourceRoot(t *testing.T) {
	root := t.TempDir()
	realSource := filepath.Join(root, "real-source")
	linkSource := filepath.Join(root, "source-link")
	mustMkdir(t, realSource)
	if err := os.Symlink(realSource, linkSource); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	_, err := validateJob(runSettings{}, root, "", extractionRow{
		ID:          "symlink-source",
		Type:        jobTypeCompare,
		Source:      linkSource,
		Destination: filepath.Join(root, "destination"),
	})
	if err == nil || !strings.Contains(err.Error(), "symlink or junction") {
		t.Fatalf("expected symlink root error, got %v", err)
	}
}

func TestValidateJobRejectsSymlinkInDestinationParents(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(root, "input")
	source := filepath.Join(root, "source")
	realParent := filepath.Join(root, "real-parent")
	linkParent := filepath.Join(root, "link-parent")
	mustMkdir(t, input)
	mustMkdir(t, source)
	mustMkdir(t, realParent)
	if err := os.Symlink(realParent, linkParent); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	_, err := validateJob(runSettings{}, input, "", extractionRow{
		ID:          "symlink-destination",
		Type:        jobTypeCompare,
		Source:      source,
		Destination: filepath.Join(linkParent, "destination"),
	})
	if err == nil || !strings.Contains(err.Error(), "symlink or junction") {
		t.Fatalf("expected destination parent symlink error, got %v", err)
	}
}

func TestCompareKeepsDetailsAndDoesNotChangeDestination(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(root, "input")
	source := filepath.Join(root, "source")
	destination := filepath.Join(root, "destination")
	output := filepath.Join(root, "output")
	mustMkdir(t, input)
	mustMkdir(t, source)
	mustMkdir(t, destination)
	mustWrite(t, filepath.Join(source, "added.txt"), "new\n")
	mustWrite(t, filepath.Join(destination, "removed.txt"), "old\n")

	cfg := runSettings{Parameters: map[string]any{"max_diff_mb": 1, "initial_detail": false}}
	job, err := validateJob(cfg, input, output, extractionRow{
		ID:          "compare-1",
		Type:        jobTypeCompare,
		Source:      source,
		Destination: destination,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := runValidatedJob(cfg, job, "comparison"); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(destination, "added.txt")); !os.IsNotExist(err) {
		t.Fatalf("compare created source-only file: %v", err)
	}
	contents := mustRead(t, filepath.Join(destination, "removed.txt"))
	if contents != "old\n" {
		t.Fatalf("compare changed destination: %q", contents)
	}

	report := mustRead(t, filepath.Join(job.LogRoot, "log_detailed.md"))
	for _, path := range []string{"added.txt", "removed.txt"} {
		if !strings.Contains(report, path) {
			t.Fatalf("summary report omitted %s:\n%s", path, report)
		}
	}
	if strings.Contains(report, "```diff") {
		t.Fatalf("summary report unexpectedly contains inline diff:\n%s", report)
	}
}

func TestBackupPreservesIgnoredTarget(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(root, "input")
	source := filepath.Join(input, "source")
	destination := filepath.Join(root, "destination")
	output := filepath.Join(root, "output")
	tables := filepath.Join(input, "tables")
	mustMkdir(t, source)
	mustMkdir(t, destination)
	mustMkdir(t, tables)
	mustWrite(t, filepath.Join(tables, "rules.gitignore"), "*.tmp\n")
	mustWrite(t, filepath.Join(source, "live.txt"), "live\n")
	mustWrite(t, filepath.Join(source, "ignored.tmp"), "new ignored\n")
	mustWrite(t, filepath.Join(destination, "ignored.tmp"), "keep ignored\n")

	cfg := runSettings{
		FileLocations: map[string][]string{"tableLocations": {"tables"}},
		Filenames:     map[string]string{"ignoreRules": "rules.gitignore"},
		Parameters:    map[string]any{"max_diff_mb": 1, "initial_detail": true},
	}
	job, err := validateJob(cfg, input, output, extractionRow{
		ID:          "backup-1",
		Type:        jobTypeBackup,
		Source:      source,
		Destination: destination,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := runValidatedJob(cfg, job, "backup"); err != nil {
		t.Fatal(err)
	}
	if got := mustRead(t, filepath.Join(destination, "ignored.tmp")); got != "keep ignored\n" {
		t.Fatalf("ignored target was changed or removed: %q", got)
	}
}

func TestRunPrevalidatesEveryJob(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(root, "input")
	source := filepath.Join(input, "source")
	destination := filepath.Join(root, "destination")
	output := filepath.Join(root, "output")
	mustMkdir(t, filepath.Join(input, "runsettings"))
	mustMkdir(t, filepath.Join(input, "tables"))
	mustMkdir(t, source)
	mustWrite(t, filepath.Join(source, "new.txt"), "new\n")
	mustWrite(t, filepath.Join(input, "runsettings", "runsettings.yaml"), `parameters:
  max_diff_mb: 1
  initial_detail: true
fileLocations:
  tableLocations:
    - tables
filenames:
  jobList: JobList
  ignoreRules: ""
`)
	mustWrite(t, filepath.Join(input, "tables", "JobList.csv"), strings.Join([]string{
		"ID,TYPE,SOURCE,DESTINATION",
		"1,backup," + source + "," + destination,
		"2,invalid," + source + "," + destination + "-2",
		"",
	}, "\n"))

	err := Run(filepath.Join(input, "runsettings", "runsettings.yaml"), output, "", "")
	if err == nil || !strings.Contains(err.Error(), "TYPE must be") {
		t.Fatalf("expected TYPE validation error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(destination, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("first job ran before second job was validated: %v", err)
	}
}

func TestBlankBackupDestinationUsesDedicatedMirror(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(root, "input")
	source := filepath.Join(root, "source")
	mustMkdir(t, input)
	mustMkdir(t, source)
	mustWrite(t, filepath.Join(source, "a.txt"), "a\n")

	job, err := validateJob(runSettings{Parameters: map[string]any{"max_diff_mb": 1}}, input, "", extractionRow{
		ID:     "job 1",
		Source: source,
		Type:   jobTypeBackup,
	})
	if err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(root, "output", "mirrors", "job_1")
	if job.CurrentRoot != expected {
		t.Fatalf("destination = %q, want %q", job.CurrentRoot, expected)
	}
	if job.LogRoot == job.CurrentRoot || pathsOverlap(job.LogRoot, job.CurrentRoot) {
		t.Fatal("logs overlap backup mirror")
	}
	if job.LogRoot != expected+".appMirror.log" {
		t.Fatalf("log root = %q, want destination sibling log", job.LogRoot)
	}
}

func TestDestinationUsesSiblingLogByDefault(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(root, "input")
	source := filepath.Join(root, "source")
	destination := filepath.Join(root, "release", "application")
	mustMkdir(t, input)
	mustMkdir(t, source)
	job, err := validateJob(runSettings{}, input, "", extractionRow{
		ID:          "release",
		Type:        jobTypeCompare,
		Source:      source,
		Destination: destination,
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.LogRoot != destination+".appMirror.log" {
		t.Fatalf("log root = %q, want %q", job.LogRoot, destination+".appMirror.log")
	}
}

func TestExplicitOutputOverridesLogLocation(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(root, "input")
	source := filepath.Join(root, "source")
	destination := filepath.Join(root, "destination")
	output := filepath.Join(root, "central-logs")
	mustMkdir(t, input)
	mustMkdir(t, source)
	job, err := validateJob(runSettings{}, input, output, extractionRow{
		ID:          "release",
		Type:        jobTypeCompare,
		Source:      source,
		Destination: destination,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(output, "source.log")
	if job.LogRoot != want {
		t.Fatalf("log root = %q, want %q", job.LogRoot, want)
	}
}

func TestBackupOverflowLimitRequiresDestination(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	mustMkdir(t, source)
	_, err := validateJob(runSettings{}, root, filepath.Join(root, "output"), extractionRow{
		ID:             "overflow",
		Type:           jobTypeBackup,
		Source:         source,
		OverflowSizeMB: 1,
	})
	if err == nil || !strings.Contains(err.Error(), "OVERFLOW_DESTINATION is required") {
		t.Fatalf("expected missing overflow destination error, got %v", err)
	}
}

func TestRunLockPreventsConcurrentAccess(t *testing.T) {
	root := filepath.Join(t.TempDir(), "logs")
	mustMkdir(t, root)
	release, err := acquireRunLock(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireRunLock(root); err == nil {
		t.Fatal("second lock unexpectedly succeeded")
	}
	release()
	releaseAgain, err := acquireRunLock(root)
	if err != nil {
		t.Fatalf("lock was not released: %v", err)
	}
	releaseAgain()
}

func TestValidateInterJobIsolationRejectsCrossJobOverlap(t *testing.T) {
	root := t.TempDir()
	jobs := []validatedJob{
		{
			Row:         extractionRow{ID: "writer"},
			SourceRoot:  filepath.Join(root, "source"),
			CurrentRoot: filepath.Join(root, "shared", "destination"),
			LogRoot:     filepath.Join(root, "writer.log"),
		},
		{
			Row:         extractionRow{ID: "reader"},
			SourceRoot:  filepath.Join(root, "shared"),
			CurrentRoot: filepath.Join(root, "reader-target"),
			LogRoot:     filepath.Join(root, "reader.log"),
		},
	}
	err := validateInterJobIsolation(jobs)
	if err == nil || !strings.Contains(err.Error(), "overlapping paths") {
		t.Fatalf("expected cross-job overlap error, got %v", err)
	}
}

func TestSkippedDirectoryProtectsDescendants(t *testing.T) {
	files := map[string]*fileRecord{
		"link/file.txt": {RelPath: "link/file.txt"},
		"other.txt":     {RelPath: "other.txt"},
	}
	filtered := filterFilesBySkipped(files, map[string]struct{}{"link": {}})
	if _, ok := filtered["link/file.txt"]; ok {
		t.Fatal("skipped symlink subtree was not filtered")
	}
	if _, ok := filtered["other.txt"]; !ok {
		t.Fatal("unrelated file was filtered")
	}
}

func TestJobLocksProtectSharedDestination(t *testing.T) {
	root := t.TempDir()
	job1 := validatedJob{
		SourceRoot:  filepath.Join(root, "source-1"),
		CurrentRoot: filepath.Join(root, "destination"),
		LogRoot:     filepath.Join(root, "log-1"),
	}
	job2 := validatedJob{
		SourceRoot:  filepath.Join(root, "source-2"),
		CurrentRoot: job1.CurrentRoot,
		LogRoot:     filepath.Join(root, "log-2"),
	}
	mustMkdir(t, job1.LogRoot)
	mustMkdir(t, job2.LogRoot)
	release, err := acquireJobLocks(job1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireJobLocks(job2); err == nil {
		t.Fatal("second process acquired a lock on a shared destination")
	}
	release()
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, path, contents string) {
	t.Helper()
	mustMkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
