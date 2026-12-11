package backupchangelog

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
	"unicode/utf8"

	gitignore "github.com/denormal/go-gitignore"
)

func loadIgnoreMatcher(sourceRoot, ignorePath string) (gitignore.GitIgnore, error) {
	if ignorePath == "" {
		return nil, nil
	}
	f, err := os.Open(ignorePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return gitignore.New(f, sourceRoot, nil), nil
}

func scanSource(srcRoot string, ignoreMatcher gitignore.GitIgnore, skipRel string) (map[string]*fileRecord, map[string]string, []backupEntry, []string, error) {
	files := make(map[string]*fileRecord)
	skipped := make(map[string]string)
	ignoredActions := make([]backupEntry, 0)
	dirs := make([]string, 0)
	err := filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == srcRoot {
			return nil
		}

		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)

		if skipRel != "" && rel == skipRel {
			return nil
		}
		if d.IsDir() && ignored(ignoreMatcher, rel, true) {
			ignoredActions = append(ignoredActions, backupEntry{Src: path, Status: "ignored-dir"})
			return filepath.SkipDir
		}
		if d.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}
		if !d.Type().IsRegular() {
			skipped[rel] = fmt.Sprintf("unsupported file type: %s", path)
			fmt.Printf("[appMirror] ⚠ skip unsupported source entry: %s\n", path)
			return nil
		}
		if ignored(ignoreMatcher, rel, false) {
			ignoredActions = append(ignoredActions, backupEntry{Src: path, Status: "ignored"})
			return nil
		}

		record, err := scanFileRecord(path, d, rel)
		if err != nil {
			skipped[rel] = err.Error()
			fmt.Printf("[appMirror] ⚠ skip unreadable source file: %s: %v\n", path, err)
			return nil
		}
		files[rel] = record
		return nil
	})
	sort.Slice(ignoredActions, func(i, j int) bool {
		if ignoredActions[i].Src == ignoredActions[j].Src {
			return ignoredActions[i].Status < ignoredActions[j].Status
		}
		return ignoredActions[i].Src < ignoredActions[j].Src
	})
	return files, skipped, ignoredActions, dirs, err
}

func scanCurrent(currentRoot string) (map[string]*fileRecord, map[string]string, error) {
	files := make(map[string]*fileRecord)
	skipped := make(map[string]string)
	if _, err := os.Stat(currentRoot); os.IsNotExist(err) {
		return files, skipped, nil
	}
	err := filepath.WalkDir(currentRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == currentRoot {
			return nil
		}
		rel, err := filepath.Rel(currentRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !d.Type().IsRegular() {
			if d.IsDir() {
				return nil
			}
			skipped[rel] = fmt.Sprintf("unsupported file type: %s", path)
			fmt.Printf("[appMirror] ⚠ skip unsupported target entry: %s\n", path)
			return nil
		}
		record, err := scanFileRecord(path, d, rel)
		if err != nil {
			skipped[rel] = err.Error()
			fmt.Printf("[appMirror] ⚠ skip unreadable target file: %s: %v\n", path, err)
			return nil
		}
		files[rel] = record
		return nil
	})
	return files, skipped, err
}

func ensureScannedDirs(currentRoot string, dirs []string) error {
	for _, rel := range dirs {
		if err := os.MkdirAll(filepath.Join(currentRoot, filepath.FromSlash(rel)), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func syncCurrentWithPolicy(sourceRoot, currentRoot, addedRoot, deletedRoot, modifiedRoot, overflowRoot string, srcFiles, currentFiles map[string]*fileRecord, overflowSizeMB int64) ([]backupEntry, error) {
	actions := make([]backupEntry, 0, len(srcFiles)+len(currentFiles))
	handledCurrent := make(map[string]struct{}, len(currentFiles))
	paths := make([]string, 0, len(srcFiles))
	for rel := range srcFiles {
		paths = append(paths, rel)
	}
	sort.Strings(paths)
	limitBytes := overflowSizeMB * 1024 * 1024
	for _, rel := range paths {
		currentPath := filepath.Join(currentRoot, filepath.FromSlash(rel))
		if info, err := os.Lstat(currentPath); err == nil && !info.Mode().IsRegular() {
			return actions, fmt.Errorf("destination path is not a regular file: %s", currentPath)
		} else if err != nil && !os.IsNotExist(err) {
			return actions, err
		}
		if overflowSizeMB > 0 && srcFiles[rel].Size > limitBytes {
			overflowPath := filepath.Join(overflowRoot, filepath.FromSlash(rel))
			if info, err := os.Lstat(overflowPath); err == nil && !info.Mode().IsRegular() {
				return actions, fmt.Errorf("overflow path is not a regular file: %s", overflowPath)
			} else if err != nil && !os.IsNotExist(err) {
				return actions, err
			}
		}
	}

	for _, rel := range paths {
		src := srcFiles[rel]
		sourcePath := filepath.Join(sourceRoot, filepath.FromSlash(rel))
		currentPath := filepath.Join(currentRoot, filepath.FromSlash(rel))
		cur := currentFiles[rel]

		if overflowSizeMB > 0 && src.Size > limitBytes {
			if overflowRoot == "" {
				return actions, fmt.Errorf("overflow destination is required for %s", rel)
			}

			overflowPath := filepath.Join(overflowRoot, filepath.FromSlash(rel))
			overflowExists := fileExists(overflowPath)
			createdOverflow := false
			if !overflowExists {
				if err := copyRecord(overflowPath, src); err != nil {
					return actions, err
				}
				createdOverflow = true
			}
			if cur != nil {
				if err := archiveDeletedRecord(deletedRoot, rel, cur); err != nil {
					if createdOverflow {
						_ = removeWritableFile(overflowPath)
					}
					return actions, err
				}
				if err := removeWritableFile(currentPath); err != nil {
					if createdOverflow {
						_ = removeWritableFile(overflowPath)
					}
					return actions, err
				}
				actions = append(actions, backupEntry{Src: currentPath, Dst: currentPath, Status: "removed-over-limit"})
				handledCurrent[rel] = struct{}{}
			}
			if overflowExists {
				actions = append(actions, backupEntry{Src: sourcePath, Dst: overflowPath, Status: "skipped-overflow-existing"})
				continue
			}
			actions = append(actions, backupEntry{Src: sourcePath, Dst: overflowPath, Status: "added-overflow"})
			continue
		}

		if cur != nil && cur.Hash == src.Hash {
			actions = append(actions, backupEntry{Src: sourcePath, Dst: currentPath, Status: "unchanged"})
			handledCurrent[rel] = struct{}{}
			continue
		}
		if cur != nil {
			if err := archiveModifiedRecord(modifiedRoot, rel, cur, src); err != nil {
				return actions, err
			}
			if err := copyRecord(currentPath, src); err != nil {
				return actions, err
			}
			actions = append(actions, backupEntry{Src: sourcePath, Dst: currentPath, Status: "modified"})
		} else {
			if err := archiveAddedRecord(addedRoot, rel, src); err != nil {
				return actions, err
			}
			if err := copyRecord(currentPath, src); err != nil {
				return actions, err
			}
			actions = append(actions, backupEntry{Src: sourcePath, Dst: currentPath, Status: "added"})
		}
		handledCurrent[rel] = struct{}{}
	}

	currentPaths := make([]string, 0, len(currentFiles))
	for rel := range currentFiles {
		currentPaths = append(currentPaths, rel)
	}
	sort.Strings(currentPaths)
	for _, rel := range currentPaths {
		if _, ok := handledCurrent[rel]; ok {
			continue
		}
		dstPath := filepath.Join(currentRoot, filepath.FromSlash(rel))
		if cur := currentFiles[rel]; cur != nil {
			if err := archiveDeletedRecord(deletedRoot, rel, cur); err != nil {
				return actions, err
			}
		}
		if err := removeWritableFile(dstPath); err != nil {
			return actions, err
		}
		actions = append(actions, backupEntry{Src: dstPath, Dst: dstPath, Status: "removed"})
	}
	return actions, nil
}

func archiveDeletedRecord(deletedRoot, rel string, src *fileRecord) error {
	if deletedRoot == "" || src == nil {
		return nil
	}
	archivePath := filepath.Join(deletedRoot, filepath.FromSlash(rel))
	return copyRecord(archivePath, src)
}

func archiveAddedRecord(addedRoot, rel string, src *fileRecord) error {
	if addedRoot == "" || src == nil {
		return nil
	}
	archivePath := filepath.Join(addedRoot, filepath.FromSlash(rel))
	return copyRecord(archivePath, src)
}

func archiveModifiedRecord(modifiedRoot, rel string, oldSrc, newSrc *fileRecord) error {
	if modifiedRoot == "" || oldSrc == nil || newSrc == nil {
		return nil
	}
	oldPath := filepath.Join(modifiedRoot, "original", filepath.FromSlash(rel))
	newPath := filepath.Join(modifiedRoot, "new", filepath.FromSlash(rel))
	if err := copyRecord(oldPath, oldSrc); err != nil {
		return err
	}
	return copyRecord(newPath, newSrc)
}

func copyRecord(dstPath string, src *fileRecord) error {
	if src == nil || src.Path == "" {
		return fmt.Errorf("source record has no file path")
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(dstPath), ".appMirror-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	removeTemp := true
	defer func() {
		temp.Close()
		if removeTemp {
			_ = removeWritableFile(tempPath)
		}
	}()
	source, err := os.Open(src.Path)
	if err != nil {
		return fmt.Errorf("open source %s: %w", src.Path, err)
	}
	defer source.Close()
	if err := temp.Chmod(src.Mode.Perm()); err != nil {
		return err
	}
	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(temp, hasher), source)
	if err != nil {
		return err
	}
	if written != src.Size || hex.EncodeToString(hasher.Sum(nil)) != src.Hash {
		return fmt.Errorf("source changed while copying: %s", src.Path)
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	rollbackPath := ""
	if _, err := os.Stat(dstPath); err == nil {
		rollback, err := os.CreateTemp(filepath.Dir(dstPath), ".appMirror-rollback-*")
		if err != nil {
			return err
		}
		rollbackPath = rollback.Name()
		rollback.Close()
		os.Remove(rollbackPath)
		if err := os.Rename(dstPath, rollbackPath); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(tempPath, dstPath); err != nil {
		if rollbackPath != "" {
			_ = os.Rename(rollbackPath, dstPath)
		}
		return err
	}
	removeTemp = false
	if err := os.Chtimes(dstPath, src.ModTime, src.ModTime); err != nil {
		_ = removeWritableFile(dstPath)
		if rollbackPath != "" {
			_ = os.Rename(rollbackPath, dstPath)
		}
		return err
	}
	if rollbackPath != "" {
		if err := removeWritableFile(rollbackPath); err != nil {
			_ = removeWritableFile(dstPath)
			_ = os.Rename(rollbackPath, dstPath)
			return err
		}
	}
	return nil
}

func removeWritableFile(path string) error {
	if err := os.Remove(path); err == nil || os.IsNotExist(err) {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	mode := info.Mode()
	if mode.Perm()&0o200 == 0 {
		if err := os.Chmod(path, mode.Perm()|0o200); err != nil {
			return err
		}
	}
	return os.Remove(path)
}

func ignored(ignoreMatcher gitignore.GitIgnore, rel string, isDir bool) bool {
	if ignoreMatcher == nil || rel == "." {
		return false
	}
	m := ignoreMatcher.Relative(rel, isDir)
	return m != nil && m.Ignore()
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func scanFileRecord(path string, d fs.DirEntry, rel string) (*fileRecord, error) {
	info, err := d.Info()
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	hasher := sha256.New()
	detector := &textDetector{valid: true}
	size, err := io.Copy(io.MultiWriter(hasher, detector), f)
	if err != nil {
		return nil, err
	}
	return &fileRecord{
		Path:    path,
		RelPath: rel,
		Hash:    hex.EncodeToString(hasher.Sum(nil)),
		Size:    size,
		Mode:    info.Mode(),
		ModTime: info.ModTime(),
		IsText:  detector.text(),
	}, nil
}

type textDetector struct {
	valid   bool
	pending []byte
}

func (d *textDetector) Write(p []byte) (int, error) {
	originalLen := len(p)
	if !d.valid {
		return originalLen, nil
	}
	data := make([]byte, 0, len(d.pending)+len(p))
	data = append(data, d.pending...)
	data = append(data, p...)
	d.pending = nil
	if bytes.IndexByte(data, 0) >= 0 {
		d.valid = false
		return originalLen, nil
	}
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			if !utf8.FullRune(data) && len(data) < utf8.UTFMax {
				d.pending = append(d.pending, data...)
				return originalLen, nil
			}
			d.valid = false
			return originalLen, nil
		}
		data = data[size:]
	}
	return originalLen, nil
}

func (d *textDetector) text() bool {
	return d.valid && len(d.pending) == 0
}

func writeBackupInfo(path string, runID string, now time.Time, entries []backupEntry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	exists := fileExists(path)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	w := csv.NewWriter(f)
	if !exists {
		if err := w.Write([]string{"run_id", "src", "dst", "status"}); err != nil {
			return err
		}
	}
	for _, entry := range entries {
		if entry.Status == "unchanged" {
			continue
		}
		if err := w.Write([]string{runID, entry.Src, entry.Dst, entry.Status}); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

func newBackupRunID() string {
	return time.Now().Format("20060102_150405000")
}
