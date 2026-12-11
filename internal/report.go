package backupchangelog

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pmezard/go-difflib/difflib"
)

func diffTrees(srcFiles, currentFiles map[string]*fileRecord) []changeEntry {
	paths := make([]string, 0, len(srcFiles)+len(currentFiles))
	seen := map[string]struct{}{}
	for p := range srcFiles {
		paths = append(paths, p)
		seen[p] = struct{}{}
	}
	for p := range currentFiles {
		if _, ok := seen[p]; !ok {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)

	changes := make([]changeEntry, 0)
	for _, p := range paths {
		src, srcOK := srcFiles[p]
		cur, curOK := currentFiles[p]
		switch {
		case srcOK && !curOK:
			changes = append(changes, changeEntry{Kind: changeAdded, Current: src})
		case !srcOK && curOK:
			changes = append(changes, changeEntry{Kind: changeRemoved, Previous: cur})
		case srcOK && curOK && src.Hash != cur.Hash:
			changes = append(changes, changeEntry{Kind: changeModified, Current: src, Previous: cur})
		}
	}
	return changes
}

func countChanges(changes []changeEntry) (int, int, int) {
	added := 0
	modified := 0
	removed := 0
	for _, ch := range changes {
		switch ch.Kind {
		case changeAdded:
			added++
		case changeModified:
			modified++
		case changeRemoved:
			removed++
		}
	}
	return added, modified, removed
}

func buildReport(title string, now time.Time, srcRoot, currentRoot, reportPath string, changes []changeEntry, maxDiffBytes int64, fullDetail bool) string {
	var b strings.Builder
	if title == "" {
		title = "Backup changelog"
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "- Time: %s\n", now.Format(time.RFC3339))
	fmt.Fprintf(&b, "- Source: %s\n", srcRoot)
	fmt.Fprintf(&b, "- Mirror: %s\n", currentRoot)
	fmt.Fprintf(&b, "- Report: %s\n\n", reportPath)

	if len(changes) == 0 {
		b.WriteString("No changes.\n")
		return b.String()
	}

	if !fullDetail {
		added, modified, removed := countChanges(changes)
		fmt.Fprintf(&b, "## Summary\n\n- Added: %d\n- Modified: %d\n- Removed: %d\n\n", added, modified, removed)
		writePaths := func(title string, kind changeKind) {
			items := filterChanges(changes, kind)
			if len(items) == 0 {
				return
			}
			fmt.Fprintf(&b, "### %s\n\n", title)
			for _, ch := range items {
				fmt.Fprintf(&b, "- `%s`\n", pathOf(ch))
			}
			b.WriteString("\n")
		}
		writePaths("Added", changeAdded)
		writePaths("Modified", changeModified)
		writePaths("Removed", changeRemoved)
		b.WriteString("Inline diff omitted by configuration (`initial_detail: false`).\n")
		return b.String()
	}

	writeSection := func(title string, kind changeKind) {
		items := filterChanges(changes, kind)
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "## %s\n\n", title)
		for _, ch := range items {
			writeChange(&b, ch, maxDiffBytes)
		}
		b.WriteString("\n")
	}

	writeSection("Added", changeAdded)
	writeSection("Modified", changeModified)
	writeSection("Removed", changeRemoved)
	return b.String()
}

func filterChanges(changes []changeEntry, kind changeKind) []changeEntry {
	out := make([]changeEntry, 0)
	for _, ch := range changes {
		if ch.Kind == kind {
			out = append(out, ch)
		}
	}
	sort.Slice(out, func(i, j int) bool { return pathOf(out[i]) < pathOf(out[j]) })
	return out
}

func writeChange(b *strings.Builder, ch changeEntry, maxDiffBytes int64) {
	switch ch.Kind {
	case changeAdded:
		fmt.Fprintf(b, "- `%s` (%s, %d bytes)\n", ch.Current.RelPath, fileKind(ch.Current), ch.Current.Size)
		if canInlineDiff(ch.Current, nil, maxDiffBytes) {
			b.WriteString("```diff\n")
			b.WriteString(renderRecordDiff(nil, ch.Current))
			b.WriteString("```\n")
		} else if ch.Current.IsText {
			fmt.Fprintf(b, "  - diff omitted: file too large (%d bytes > %d MB)\n", ch.Current.Size, maxDiffBytes/(1024*1024))
		}
	case changeModified:
		fmt.Fprintf(b, "- `%s` (%s, %d -> %d bytes)\n", ch.Current.RelPath, fileKind(ch.Current), ch.Previous.Size, ch.Current.Size)
		if canInlineDiff(ch.Current, ch.Previous, maxDiffBytes) {
			b.WriteString("```diff\n")
			b.WriteString(renderRecordDiff(ch.Previous, ch.Current))
			b.WriteString("```\n")
		} else if ch.Current.IsText && ch.Previous.IsText {
			fmt.Fprintf(b, "  - diff omitted: file too large (%d bytes > %d MB)\n", max(ch.Current.Size, ch.Previous.Size), maxDiffBytes/(1024*1024))
		} else {
			fmt.Fprintf(b, "  - old: `%s`\n", ch.Previous.Hash)
			fmt.Fprintf(b, "  - new: `%s`\n", ch.Current.Hash)
		}
	case changeRemoved:
		fmt.Fprintf(b, "- `%s` (%s, %d bytes removed)\n", ch.Previous.RelPath, fileKind(ch.Previous), ch.Previous.Size)
		if canInlineDiff(nil, ch.Previous, maxDiffBytes) {
			b.WriteString("```diff\n")
			b.WriteString(renderRecordDiff(ch.Previous, nil))
			b.WriteString("```\n")
		} else if ch.Previous.IsText {
			fmt.Fprintf(b, "  - diff omitted: file too large (%d bytes > %d MB)\n", ch.Previous.Size, maxDiffBytes/(1024*1024))
		}
	}
}

func renderRecordDiff(oldRecord, newRecord *fileRecord) string {
	oldData, err := readRecordSnapshot(oldRecord)
	if err != nil {
		return fmt.Sprintf("diff unavailable: %v\n", err)
	}
	newData, err := readRecordSnapshot(newRecord)
	if err != nil {
		return fmt.Sprintf("diff unavailable: %v\n", err)
	}
	relPath := ""
	switch {
	case newRecord != nil:
		relPath = newRecord.RelPath
	case oldRecord != nil:
		relPath = oldRecord.RelPath
	}
	return renderDiff(oldData, newData, relPath)
}

func readRecordSnapshot(record *fileRecord) ([]byte, error) {
	if record == nil {
		return nil, nil
	}
	f, err := os.Open(record.Path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", record.Path, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, record.Size+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", record.Path, err)
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != record.Size || hex.EncodeToString(sum[:]) != record.Hash {
		return nil, fmt.Errorf("file changed after scan: %s", record.Path)
	}
	return data, nil
}

func canInlineDiff(current, previous *fileRecord, maxDiffBytes int64) bool {
	if maxDiffBytes <= 0 {
		return true
	}
	if current != nil {
		if !current.IsText || current.Size > maxDiffBytes {
			return false
		}
	}
	if previous != nil {
		if !previous.IsText || previous.Size > maxDiffBytes {
			return false
		}
	}
	return current != nil || previous != nil
}

func renderDiff(oldData, newData []byte, relPath string) string {
	oldLines := splitLines(oldData)
	newLines := splitLines(newData)
	d, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A:        oldLines,
		B:        newLines,
		FromFile: "a/" + relPath,
		ToFile:   "b/" + relPath,
		Context:  3,
	})
	if err != nil {
		return fmt.Sprintf("diff error: %v\n", err)
	}
	if !strings.HasSuffix(d, "\n") {
		d += "\n"
	}
	return d
}

func splitLines(data []byte) []string {
	if len(data) == 0 {
		return []string{}
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.SplitAfter(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func fileKind(rec *fileRecord) string {
	if rec.IsText {
		return "text"
	}
	return "binary"
}

func pathOf(ch changeEntry) string {
	if ch.Current != nil {
		return ch.Current.RelPath
	}
	return ch.Previous.RelPath
}

func max(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func appendChangelog(path, report string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	exists := false
	if info, err := os.Stat(path); err == nil && info.Size() > 0 {
		exists = true
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	if exists {
		if _, err := f.WriteString("\n---\n\n"); err != nil {
			return err
		}
	}
	if _, err := f.WriteString(report); err != nil {
		return err
	}
	if !strings.HasSuffix(report, "\n") {
		if _, err := f.WriteString("\n"); err != nil {
			return err
		}
	}
	return nil
}
