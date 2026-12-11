package backupchangelog

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScanSourceCollectsFilesIgnoredActionsAndDirsOnce(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	mustMkdir(t, filepath.Join(source, "nested", "ignored"))
	mustWrite(t, filepath.Join(source, "nested", "file.txt"), "hello")
	mustWrite(t, filepath.Join(source, "nested", "ignored", "skip.tmp"), "skip")
	ignorePath := filepath.Join(root, "rules.gitignore")
	mustWrite(t, ignorePath, "*.tmp\n")
	matcher, err := loadIgnoreMatcher(source, ignorePath)
	if err != nil {
		t.Fatal(err)
	}

	files, skipped, ignored, dirs, err := scanSource(source, matcher, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files["nested/file.txt"] == nil {
		t.Fatalf("files = %v", files)
	}
	if len(skipped) != 0 {
		t.Fatalf("skipped = %v", skipped)
	}
	if len(ignored) != 1 || ignored[0].Status != "ignored" {
		t.Fatalf("ignored = %v", ignored)
	}
	found := false
	for _, dir := range dirs {
		if dir == "nested" {
			found = true
		}
	}
	if !found {
		t.Fatalf("dirs = %v, missing nested", dirs)
	}
}

func TestTextDetectorAcceptsSplitUTF8Rune(t *testing.T) {
	detector := &textDetector{valid: true}
	data := []byte("A你好B")
	for _, part := range [][]byte{data[:2], data[2:4], data[4:]} {
		if _, err := detector.Write(part); err != nil {
			t.Fatal(err)
		}
	}
	if !detector.text() {
		t.Fatal("valid UTF-8 split across writes was rejected")
	}
}

func TestArchiveModifiedRecordUsesDistinctTrees(t *testing.T) {
	root := t.TempDir()
	records := map[string]*fileRecord{
		"old-a": makeRecord(t, filepath.Join(root, "sources", "old-a.txt"), "old-a"),
		"new-a": makeRecord(t, filepath.Join(root, "sources", "new-a.txt"), "new-a"),
		"old-b": makeRecord(t, filepath.Join(root, "sources", "old-b.txt"), "old-b"),
		"new-b": makeRecord(t, filepath.Join(root, "sources", "new-b.txt"), "new-b"),
	}
	archive := filepath.Join(root, "archive")
	if err := archiveModifiedRecord(archive, "a.txt", records["old-a"], records["new-a"]); err != nil {
		t.Fatal(err)
	}
	if err := archiveModifiedRecord(archive, "a_modified.txt", records["old-b"], records["new-b"]); err != nil {
		t.Fatal(err)
	}

	assertFileContents(t, filepath.Join(archive, "original", "a.txt"), "old-a")
	assertFileContents(t, filepath.Join(archive, "new", "a.txt"), "new-a")
	assertFileContents(t, filepath.Join(archive, "original", "a_modified.txt"), "old-b")
	assertFileContents(t, filepath.Join(archive, "new", "a_modified.txt"), "new-b")
}

func TestCopyRecordReplacesExistingFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "file.txt")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	modTime := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	record := makeRecord(t, filepath.Join(root, "source.txt"), "new")
	record.ModTime = modTime
	if err := copyRecord(path, record); err != nil {
		t.Fatal(err)
	}
	assertFileContents(t, path, "new")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(modTime) {
		t.Fatalf("modification time = %v, want %v", info.ModTime(), modTime)
	}
}

func TestCopyRecordRejectsChangedSource(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source.txt")
	destination := filepath.Join(root, "destination.txt")
	data := []byte("snapshot")
	sum := sha256.Sum256(data)
	if err := os.WriteFile(source, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	record := &fileRecord{
		Path:    source,
		Hash:    hex.EncodeToString(sum[:]),
		Size:    int64(len(data)),
		Mode:    0o644,
		ModTime: time.Now(),
	}
	if err := os.WriteFile(source, []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := copyRecord(destination, record); err == nil {
		t.Fatal("copy succeeded after source changed")
	}
	assertFileContents(t, destination, "original")
}

func TestSyncRejectsDestinationDirectoryBeforeMutation(t *testing.T) {
	root := t.TempDir()
	sourceRoot := filepath.Join(root, "source")
	currentRoot := filepath.Join(root, "current")
	mustMkdir(t, sourceRoot)
	mustMkdir(t, filepath.Join(currentRoot, "folder"))
	record := makeRecord(t, filepath.Join(sourceRoot, "folder"), "file")

	actions, err := syncCurrentWithPolicy(
		sourceRoot,
		currentRoot,
		filepath.Join(root, "added"),
		filepath.Join(root, "deleted"),
		filepath.Join(root, "modified"),
		"",
		map[string]*fileRecord{"folder": record},
		map[string]*fileRecord{},
		0,
	)
	if err == nil || len(actions) != 0 {
		t.Fatalf("expected preflight error with no actions, got actions=%v err=%v", actions, err)
	}
	info, statErr := os.Stat(filepath.Join(currentRoot, "folder"))
	if statErr != nil || !info.IsDir() {
		t.Fatalf("destination directory was changed: %v", statErr)
	}
}

func TestSyncReturnsCompletedActionsAfterFailure(t *testing.T) {
	root := t.TempDir()
	sourceRoot := filepath.Join(root, "source")
	currentRoot := filepath.Join(root, "current")
	mustMkdir(t, sourceRoot)
	first := makeRecord(t, filepath.Join(sourceRoot, "a.txt"), "a")
	second := makeRecord(t, filepath.Join(sourceRoot, "z.txt"), "z")
	if err := os.Remove(second.Path); err != nil {
		t.Fatal(err)
	}

	actions, err := syncCurrentWithPolicy(
		sourceRoot,
		currentRoot,
		filepath.Join(root, "added"),
		filepath.Join(root, "deleted"),
		filepath.Join(root, "modified"),
		"",
		map[string]*fileRecord{"a.txt": first, "z.txt": second},
		map[string]*fileRecord{},
		0,
	)
	if err == nil {
		t.Fatal("expected changed source error")
	}
	if len(actions) != 1 || actions[0].Status != "added" {
		t.Fatalf("completed actions not returned: %v", actions)
	}
	assertFileContents(t, filepath.Join(currentRoot, "a.txt"), "a")
}

func TestOverflowCopyFailurePreservesMirror(t *testing.T) {
	root := t.TempDir()
	sourceRoot := filepath.Join(root, "source")
	currentRoot := filepath.Join(root, "current")
	overflowRoot := filepath.Join(root, "overflow")
	mustMkdir(t, sourceRoot)
	mustMkdir(t, currentRoot)
	record := makeRecord(t, filepath.Join(sourceRoot, "large.bin"), "new")
	current := makeRecord(t, filepath.Join(currentRoot, "large.bin"), "old")
	record.Size = 2 * 1024 * 1024
	if err := os.WriteFile(record.Path, []byte("changed-after-scan"), 0o644); err != nil {
		t.Fatal(err)
	}

	actions, err := syncCurrentWithPolicy(
		sourceRoot,
		currentRoot,
		filepath.Join(root, "added"),
		filepath.Join(root, "deleted"),
		filepath.Join(root, "modified"),
		overflowRoot,
		map[string]*fileRecord{"large.bin": record},
		map[string]*fileRecord{"large.bin": current},
		1,
	)
	if err == nil || len(actions) != 0 {
		t.Fatalf("expected overflow copy error with no actions, got %v, %v", actions, err)
	}
	assertFileContents(t, current.Path, "old")
}

func TestCopyRecordReplacesReadOnlyFile(t *testing.T) {
	root := t.TempDir()
	destination := filepath.Join(root, "readonly.txt")
	if err := os.WriteFile(destination, []byte("old"), 0o444); err != nil {
		t.Fatal(err)
	}
	record := makeRecord(t, filepath.Join(root, "new.txt"), "new")
	if err := copyRecord(destination, record); err != nil {
		t.Fatal(err)
	}
	assertFileContents(t, destination, "new")
}

func makeRecord(t *testing.T, path, contents string) *fileRecord {
	t.Helper()
	mustMkdir(t, filepath.Dir(path))
	data := []byte(contents)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return &fileRecord{
		Path:    path,
		RelPath: filepath.Base(path),
		Hash:    hex.EncodeToString(sum[:]),
		Size:    int64(len(data)),
		Mode:    0o644,
		ModTime: time.Now(),
		IsText:  true,
	}
}

func assertFileContents(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Fatalf("%s = %q, want %q", path, data, want)
	}
}
