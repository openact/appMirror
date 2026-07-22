package backupchangelog

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func Run(configPath, outputDir, runRowID, nameLabel string) error {
	runCfg, inputDir, err := loadRunSettings(configPath)
	if err != nil {
		return err
	}

	extractions, err := loadBackupJobRows(inputDir, runCfg, runRowID)
	if err != nil {
		return err
	}
	for _, extraction := range extractions {
		if err := runSingleJob(runCfg, inputDir, outputDir, extraction, nameLabel); err != nil {
			return err
		}
	}
	return nil
}

func runSingleJob(runCfg runSettings, inputDir, outputDir string, extraction extractionRow, nameLabel string) error {
	jobType := normalizeJobType(extraction.Type)

	sourceInput := extraction.Source
	destinationInput := extraction.Destination
	ignoreInput := extraction.Ignore
	overflowInput := extraction.OverflowDestination
	overflowSizeMB := extraction.OverflowSizeMB
	maxDiffMB := runCfg.parameterInt("max_diff_mb", 1)
	if maxDiffMB <= 0 {
		maxDiffMB = 1
	}

	if sourceInput == "" {
		return fmt.Errorf("source is required via JobList.csv or overrides")
	}

	sourceRoot, err := resolvePath(inputDir, sourceInput)
	if err != nil {
		return err
	}
	outputBase := outputDir
	if strings.TrimSpace(outputBase) == "" {
		outputBase = inputDir
	}

	destinationRoot := ""
	if strings.TrimSpace(destinationInput) != "" {
		if !filepath.IsAbs(strings.TrimSpace(destinationInput)) {
			return fmt.Errorf("destination must be an absolute path: %s", destinationInput)
		}
		destinationRoot, err = resolvePath(outputBase, destinationInput)
		if err != nil {
			return err
		}
	}

	now := time.Now()
	currentName := filepath.Base(filepath.Clean(sourceRoot))
	currentRoot := ""
	logRoot := filepath.Join(outputBase, currentName+".log")
	reportPath := flatLogPath(logRoot, "log_detailed.md")
	backupInfoPath := filepath.Join(logRoot, "log_brief.csv")
	runID, err := nextBackupRunID(backupInfoPath)
	if err != nil {
		return err
	}
	archiveLabel := sanitizeArchiveLabel(nameLabel)
	if archiveLabel == "" {
		archiveLabel = fmt.Sprintf("%d", runID)
	}
	archiveRoot := filepath.Join(logRoot, fmt.Sprintf("%s_%s", now.Format("20060102"), archiveLabel))
	if err := os.RemoveAll(archiveRoot); err != nil {
		return err
	}
	if err := os.MkdirAll(archiveRoot, 0o755); err != nil {
		return err
	}
	addedRoot := filepath.Join(archiveRoot, "added")
	deletedRoot := filepath.Join(archiveRoot, "deleted")
	modifiedRoot := filepath.Join(archiveRoot, "modified")
	archiveReportPath := filepath.Join(archiveRoot, "log_detailed.md")
	archiveBriefPath := filepath.Join(archiveRoot, "log_brief.csv")

	tableLocations := resolveTableLocations(inputDir, runCfg)
	defaultIgnoreRules := strings.TrimSpace(runCfg.Filenames["ignoreRules"])
	overflowPath := ""
	if strings.TrimSpace(overflowInput) != "" {
		if !filepath.IsAbs(strings.TrimSpace(overflowInput)) {
			return fmt.Errorf("overflow destination must be an absolute path: %s", overflowInput)
		}
		overflowPath, err = resolvePath(outputBase, overflowInput)
		if err != nil {
			return err
		}
	}

	ignorePath := ""
	if ignoreInput != "" {
		if path, findErr := findTableFile(inputDir, tableLocations, ignoreInput); findErr == nil {
			ignorePath = path
		} else {
			ignorePath, err = resolvePath(inputDir, ignoreInput)
			if err != nil {
				return err
			}
		}
	} else if defaultIgnoreRules != "" {
		if path, findErr := findTableFile(inputDir, tableLocations, defaultIgnoreRules); findErr == nil {
			ignorePath = path
		}
	} else if path, findErr := findTableFile(inputDir, tableLocations, "rules.gitignore"); findErr == nil {
		ignorePath = path
	} else {
		candidate := filepath.Join(inputDir, "rules.gitignore")
		if fileExists(candidate) {
			ignorePath = candidate
		}
	}

	matcher, err := loadIgnoreMatcher(sourceRoot, ignorePath)
	if err != nil {
		return err
	}

	ignoreRel := ""
	if ignorePath != "" {
		rel, relErr := filepath.Rel(sourceRoot, ignorePath)
		if relErr == nil && !strings.HasPrefix(rel, "..") {
			ignoreRel = filepath.ToSlash(rel)
		}
	}
	if destinationRoot == "" {
		if jobType == jobTypeCompare {
			return fmt.Errorf("destination is required for compare jobs")
		}
		destinationRoot = outputBase
	}
	currentRoot = destinationRoot
	if overflowPath != "" && pathInsideOrEqual(currentRoot, overflowPath) {
		return fmt.Errorf("overflow destination must not be inside destination: %s", overflowPath)
	}

	if jobType == jobTypeBackup {
		if err := ensureSourceDirs(sourceRoot, currentRoot, matcher, ignoreRel); err != nil {
			return err
		}
	}

	srcFiles, srcSkipped, err := scanSource(sourceRoot, matcher, ignoreRel)
	if err != nil {
		return err
	}
	currentFiles, currentSkipped, err := scanCurrent(currentRoot)
	if err != nil {
		return err
	}
	skippedRel := mergeSkippedPaths(srcSkipped, currentSkipped)
	if len(skippedRel) > 0 {
		srcFiles = filterFilesBySkipped(srcFiles, skippedRel)
		currentFiles = filterFilesBySkipped(currentFiles, skippedRel)
	}
	var changes []changeEntry
	var briefEntries []backupEntry
	if jobType == jobTypeCompare {
		changes = diffTrees(srcFiles, currentFiles)
		briefEntries = briefEntriesFromChanges(sourceRoot, currentRoot, changes)
	} else {
		reportSrcFiles := filterOverflowUnchanged(srcFiles, overflowSizeMB)
		changes = diffTrees(reportSrcFiles, currentFiles)
	}
	maxDiffBytes := maxDiffMB * 1024 * 1024
	reportTitle := fmt.Sprintf("%s_%s", now.Format("20060102"), archiveLabel)
	fullDetail := runCfg.parameterBool("initial_detail", true)
	if !fullDetail && jobType == jobTypeBackup && len(currentFiles) > 0 {
		fullDetail = true
	}
	report := buildReport(reportTitle, now, sourceRoot, currentRoot, reportPath, changes, maxDiffBytes, fullDetail)

	added, modified, removed := countChanges(changes)
	fmt.Printf("run: %s\n", extraction.ID)
	fmt.Printf("source: %s\n", sourceRoot)
	fmt.Printf("destination: %s\n", currentRoot)
	fmt.Printf("changes: +%d ~%d -%d (total %d)\n", added, modified, removed, len(changes))
	fmt.Printf("report: %s\n", reportPath)
	fmt.Printf("backup info: %s\n", backupInfoPath)

	var backupActions []backupEntry
	if jobType == jobTypeCompare {
		backupActions = briefEntries
	} else {
		backupActions, err = syncCurrentWithPolicy(sourceRoot, currentRoot, addedRoot, deletedRoot, modifiedRoot, overflowPath, srcFiles, currentFiles, overflowSizeMB)
		if err != nil {
			return err
		}
		ignoredActions, err := scanIgnoredActions(sourceRoot, matcher, ignoreRel)
		if err != nil {
			return err
		}
		backupActions = append(ignoredActions, backupActions...)
	}

	if err := os.MkdirAll(filepath.Dir(reportPath), 0o755); err != nil {
		return err
	}
	if err := appendChangelog(reportPath, report); err != nil {
		return err
	}
	if err := writeBackupInfo(backupInfoPath, runID, now, backupActions); err != nil {
		return err
	}
	if err := appendChangelog(archiveReportPath, report); err != nil {
		return err
	}
	if err := writeBackupInfo(archiveBriefPath, runID, now, backupActions); err != nil {
		return err
	}
	fmt.Printf("report saved: %s\n", reportPath)
	fmt.Printf("backup info saved: %s\n", backupInfoPath)
	return nil
}

func flatLogPath(logRoot, p string) string {
	base := filepath.Base(p)
	ext := filepath.Ext(base)
	name := strings.TrimSuffix(base, ext)
	if name == "" {
		name = "changelog"
	}
	return filepath.Join(logRoot, name+ext)
}

func sanitizeArchiveLabel(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r
		case r >= 'A' && r <= 'Z':
			return r
		case r >= '0' && r <= '9':
			return r
		case r == '-', r == '_', r == '.':
			return r
		default:
			return '_'
		}
	}, s)
}

func normalizeJobType(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	switch s {
	case "", jobTypeBackup:
		return jobTypeBackup
	case jobTypeCompare:
		return jobTypeCompare
	default:
		return jobTypeBackup
	}
}

func pathInsideOrEqual(parent, child string) bool {
	parent = filepath.Clean(parent)
	child = filepath.Clean(child)
	if strings.EqualFold(parent, child) {
		return true
	}
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func briefEntriesFromChanges(sourceRoot, currentRoot string, changes []changeEntry) []backupEntry {
	entries := make([]backupEntry, 0, len(changes))
	for _, ch := range changes {
		switch ch.Kind {
		case changeAdded:
			rel := ch.Current.RelPath
			entries = append(entries, backupEntry{
				Src:    filepath.Join(sourceRoot, filepath.FromSlash(rel)),
				Dst:    filepath.Join(currentRoot, filepath.FromSlash(rel)),
				Status: "added",
			})
		case changeModified:
			rel := ch.Current.RelPath
			entries = append(entries, backupEntry{
				Src:    filepath.Join(sourceRoot, filepath.FromSlash(rel)),
				Dst:    filepath.Join(currentRoot, filepath.FromSlash(rel)),
				Status: "modified",
			})
		case changeRemoved:
			rel := ch.Previous.RelPath
			dst := filepath.Join(currentRoot, filepath.FromSlash(rel))
			entries = append(entries, backupEntry{
				Src:    dst,
				Dst:    dst,
				Status: "removed",
			})
		}
	}
	return entries
}

func mergeSkippedPaths(maps ...map[string]string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, m := range maps {
		for rel := range m {
			out[rel] = struct{}{}
		}
	}
	return out
}

func filterFilesBySkipped(files map[string]*fileRecord, skipped map[string]struct{}) map[string]*fileRecord {
	if len(skipped) == 0 {
		return files
	}
	filtered := make(map[string]*fileRecord, len(files))
	for rel, rec := range files {
		if _, ok := skipped[rel]; ok {
			continue
		}
		filtered[rel] = rec
	}
	return filtered
}
