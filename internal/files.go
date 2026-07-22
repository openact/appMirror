package backupchangelog

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"io/fs"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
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

func scanSource(srcRoot string, ignoreMatcher gitignore.GitIgnore, skipRel string) (map[string]*fileRecord, map[string]string, error) {
	files := make(map[string]*fileRecord)
	skipped := make(map[string]string)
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
			return filepath.SkipDir
		}
		if !d.Type().IsRegular() {
			if d.IsDir() {
				return nil
			}
			skipped[rel] = fmt.Sprintf("unsupported file type: %s", path)
			fmt.Printf("[appMirror] ⚠ skip unsupported source entry: %s\n", path)
			return nil
		}
		if ignored(ignoreMatcher, rel, false) {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			skipped[rel] = err.Error()
			fmt.Printf("[appMirror] ⚠ skip unreadable source file: %s: %v\n", path, err)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			skipped[rel] = err.Error()
			fmt.Printf("[appMirror] ⚠ skip unreadable source file info: %s: %v\n", path, err)
			return nil
		}
		sum := sha256.Sum256(data)
		files[rel] = &fileRecord{
			RelPath: rel,
			Hash:    hex.EncodeToString(sum[:]),
			Size:    int64(len(data)),
			Mode:    info.Mode(),
			ModTime: info.ModTime(),
			Data:    data,
			IsText:  isText(data),
		}
		return nil
	})
	return files, skipped, err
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
		if path == currentRoot || !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(currentRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		data, err := os.ReadFile(path)
		if err != nil {
			skipped[rel] = err.Error()
			fmt.Printf("[appMirror] ⚠ skip unreadable target file: %s: %v\n", path, err)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			skipped[rel] = err.Error()
			fmt.Printf("[appMirror] ⚠ skip unreadable target file info: %s: %v\n", path, err)
			return nil
		}
		sum := sha256.Sum256(data)
		files[rel] = &fileRecord{
			RelPath: rel,
			Hash:    hex.EncodeToString(sum[:]),
			Size:    int64(len(data)),
			Mode:    info.Mode(),
			ModTime: info.ModTime(),
			Data:    data,
			IsText:  isText(data),
		}
		return nil
	})
	return files, skipped, err
}

func scanOverflow(overflowRoot string) (map[string]*fileRecord, error) {
	files := make(map[string]*fileRecord)
	if overflowRoot == "" {
		return files, nil
	}
	if _, err := os.Stat(overflowRoot); os.IsNotExist(err) {
		return files, nil
	}
	err := filepath.WalkDir(overflowRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == overflowRoot || !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(overflowRoot, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		files[filepath.Base(rel)] = &fileRecord{
			RelPath: filepath.ToSlash(rel),
			Hash:    hex.EncodeToString(sum[:]),
			Size:    int64(len(data)),
			Mode:    info.Mode(),
			ModTime: info.ModTime(),
			Data:    data,
			IsText:  isText(data),
		}
		return nil
	})
	return files, err
}

func ensureSourceDirs(sourceRoot, currentRoot string, ignoreMatcher gitignore.GitIgnore, skipRel string) error {
	return filepath.WalkDir(sourceRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == sourceRoot {
			return nil
		}
		rel, err := filepath.Rel(sourceRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if skipRel != "" && rel == skipRel {
			return nil
		}
		if d.IsDir() && ignored(ignoreMatcher, rel, true) {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			return nil
		}
		dstDir := filepath.Join(currentRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			return err
		}
		return nil
	})
}

func filterOverflowUnchanged(srcFiles, overflowFiles map[string]*fileRecord, overflowSizeMB int64) map[string]*fileRecord {
	if overflowSizeMB <= 0 || len(overflowFiles) == 0 {
		return srcFiles
	}
	limitBytes := overflowSizeMB * 1024 * 1024
	filtered := make(map[string]*fileRecord, len(srcFiles))
	for rel, src := range srcFiles {
		if src.Size > limitBytes {
			if ov, ok := overflowFiles[filepath.Base(rel)]; ok && ov.Hash == src.Hash {
				continue
			}
		}
		filtered[rel] = src
	}
	return filtered
}

func scanIgnoredActions(srcRoot string, ignoreMatcher gitignore.GitIgnore, skipRel string) ([]backupEntry, error) {
	actions := make([]backupEntry, 0)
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
			actions = append(actions, backupEntry{Src: path, Dst: "", Status: "ignored-dir"})
			return filepath.SkipDir
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if ignored(ignoreMatcher, rel, false) {
			actions = append(actions, backupEntry{Src: path, Dst: "", Status: "ignored"})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(actions, func(i, j int) bool {
		if actions[i].Src == actions[j].Src {
			return actions[i].Status < actions[j].Status
		}
		return actions[i].Src < actions[j].Src
	})
	return actions, nil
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
		src := srcFiles[rel]
		sourcePath := filepath.Join(sourceRoot, filepath.FromSlash(rel))
		currentPath := filepath.Join(currentRoot, filepath.FromSlash(rel))
		cur := currentFiles[rel]

		if overflowSizeMB > 0 && src.Size > limitBytes {
			if cur != nil {
				if err := archiveDeletedRecord(deletedRoot, rel, cur); err != nil {
					return nil, err
				}
				if err := os.Remove(currentPath); err != nil && !os.IsNotExist(err) {
					return nil, err
				}
				actions = append(actions, backupEntry{Src: currentPath, Dst: currentPath, Status: "removed-over-limit"})
				handledCurrent[rel] = struct{}{}
			}

			if overflowRoot == "" {
				actions = append(actions, backupEntry{Src: sourcePath, Dst: currentPath, Status: "skipped-over-limit"})
				continue
			}

			overflowPath := filepath.Join(overflowRoot, filepath.Base(rel))
			if fileExists(overflowPath) {
				actions = append(actions, backupEntry{Src: sourcePath, Dst: overflowPath, Status: "skipped-overflow-existing"})
				continue
			}
			if err := copyRecord(overflowPath, src); err != nil {
				return nil, err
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
				return nil, err
			}
			if err := copyRecord(currentPath, src); err != nil {
				return nil, err
			}
			actions = append(actions, backupEntry{Src: sourcePath, Dst: currentPath, Status: "modified"})
		} else {
			if err := archiveAddedRecord(addedRoot, rel, src); err != nil {
				return nil, err
			}
			if err := copyRecord(currentPath, src); err != nil {
				return nil, err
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
				return nil, err
			}
		}
		if err := os.Remove(dstPath); err != nil && !os.IsNotExist(err) {
			return nil, err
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
	oldPath := modifiedArchivePath(modifiedRoot, rel, false)
	newPath := modifiedArchivePath(modifiedRoot, rel, true)
	if err := copyRecord(oldPath, oldSrc); err != nil {
		return err
	}
	return copyRecord(newPath, newSrc)
}

func modifiedArchivePath(modifiedRoot, rel string, modified bool) string {
	dir := filepath.Dir(rel)
	name := filepath.Base(rel)
	if modified {
		ext := filepath.Ext(name)
		base := strings.TrimSuffix(name, ext)
		name = base + "_modified" + ext
	}
	if dir == "." {
		return filepath.Join(modifiedRoot, name)
	}
	return filepath.Join(modifiedRoot, filepath.FromSlash(dir), name)
}

func copyRecord(dstPath string, src *fileRecord) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(dstPath, src.Data, src.Mode.Perm()); err != nil {
		return err
	}
	if err := os.Chmod(dstPath, src.Mode.Perm()); err != nil {
		return err
	}
	if err := os.Chtimes(dstPath, src.ModTime, src.ModTime); err != nil {
		return err
	}
	return nil
}

func ignored(ignoreMatcher gitignore.GitIgnore, rel string, isDir bool) bool {
	if ignoreMatcher == nil || rel == "." {
		return false
	}
	m := ignoreMatcher.Relative(rel, isDir)
	return m != nil && m.Ignore()
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func isText(data []byte) bool {
	if len(data) == 0 {
		return true
	}
	if bytes.Contains(data, []byte{0}) {
		return false
	}
	return utf8.Valid(data)
}

func writeBackupInfo(path string, runID int64, now time.Time, entries []backupEntry) error {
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
		if err := w.Write([]string{"run_id", "run_at", "src", "dst", "status"}); err != nil {
			return err
		}
	}
	for _, entry := range entries {
		if entry.Status == "unchanged" || strings.HasPrefix(entry.Status, "skipped") || strings.HasPrefix(entry.Status, "ignored") {
			continue
		}
		if err := w.Write([]string{strconv.FormatInt(runID, 10), now.Format("2006-01-02 15:04:05"), entry.Src, entry.Dst, entry.Status}); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

func nextBackupRunID(path string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 1, nil
		}
		return 0, err
	}
	defer f.Close()

	r := csv.NewReader(f)
	header, err := r.Read()
	if err != nil {
		if err == io.EOF {
			return 1, nil
		}
		return 0, err
	}
	if len(header) > 0 && header[0] == "run_id" {
		maxID := int64(0)
		for {
			record, err := r.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				return 0, err
			}
			if len(record) == 0 {
				continue
			}
			id, err := strconv.ParseInt(record[0], 10, 64)
			if err != nil {
				continue
			}
			if id > maxID {
				maxID = id
			}
		}
		return maxID + 1, nil
	}

	count := int64(0)
	lastRunAt := ""
	for {
		record, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
		if len(record) == 0 {
			continue
		}
		if record[0] != lastRunAt {
			count++
			lastRunAt = record[0]
		}
	}
	return count + 1, nil
}
