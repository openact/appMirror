package backupchangelog

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

func Run(configPath, outputDir, runRowID, nameLabel string) error {
	runCfg, inputDir, err := loadRunSettings(configPath)
	if err != nil {
		return err
	}
	if err := validateRunSettings(runCfg); err != nil {
		return err
	}

	rows, err := loadBackupJobRows(inputDir, runCfg)
	if err != nil {
		return err
	}
	jobs := make([]validatedJob, 0, len(rows))
	logRoots := make(map[string]string, len(rows))
	for _, row := range rows {
		job, err := validateJob(runCfg, inputDir, outputDir, row)
		if err != nil {
			return fmt.Errorf("job %q: %w", row.ID, err)
		}
		key := normalizePathKey(job.LogRoot)
		if previousID, ok := logRoots[key]; ok {
			return fmt.Errorf("jobs %q and %q resolve to the same log directory %s", previousID, row.ID, job.LogRoot)
		}
		logRoots[key] = row.ID
		jobs = append(jobs, job)
	}
	if err := validateInterJobIsolation(jobs); err != nil {
		return err
	}
	selectedJobs, err := selectJobs(jobs, runRowID)
	if err != nil {
		return err
	}
	archiveLabel, err := validateArchiveLabel(nameLabel)
	if err != nil {
		return err
	}
	if archiveLabel != "" {
		for _, job := range selectedJobs {
			if fileExists(filepath.Join(job.LogRoot, archiveLabel)) {
				return fmt.Errorf("archive already exists: %s", filepath.Join(job.LogRoot, archiveLabel))
			}
		}
	}

	for _, job := range selectedJobs {
		if err := runValidatedJob(runCfg, job, archiveLabel); err != nil {
			return fmt.Errorf("job %q failed: %w", job.Row.ID, err)
		}
	}
	return nil
}

func selectJobs(jobs []validatedJob, runID string) ([]validatedJob, error) {
	if strings.TrimSpace(runID) == "" {
		return jobs, nil
	}
	for _, job := range jobs {
		if strings.EqualFold(job.Row.ID, strings.TrimSpace(runID)) {
			return []validatedJob{job}, nil
		}
	}
	return nil, fmt.Errorf("run id %q not found", runID)
}

func validateInterJobIsolation(jobs []validatedJob) error {
	type root struct {
		name   string
		path   string
		source bool
	}
	roots := func(job validatedJob) []root {
		return []root{
			{name: "SOURCE", path: job.SourceRoot, source: true},
			{name: "DESTINATION", path: job.CurrentRoot},
			{name: "OVERFLOW_DESTINATION", path: job.OverflowRoot},
			{name: "log directory", path: job.LogRoot},
		}
	}
	for i := 0; i < len(jobs); i++ {
		for j := i + 1; j < len(jobs); j++ {
			for _, left := range roots(jobs[i]) {
				if left.path == "" {
					continue
				}
				for _, right := range roots(jobs[j]) {
					if right.path == "" || left.source && right.source {
						continue
					}
					if pathsOverlap(left.path, right.path) {
						return fmt.Errorf("jobs %q and %q have overlapping paths: %s %s and %s %s", jobs[i].Row.ID, jobs[j].Row.ID, left.name, left.path, right.name, right.path)
					}
				}
			}
		}
	}
	return nil
}

func validateJob(runCfg runSettings, inputDir, outputDir string, row extractionRow) (validatedJob, error) {
	jobType, err := normalizeJobType(row.Type)
	if err != nil {
		return validatedJob{}, err
	}
	if strings.TrimSpace(row.ID) == "" {
		return validatedJob{}, fmt.Errorf("ID is required")
	}
	if strings.TrimSpace(row.Source) == "" {
		return validatedJob{}, fmt.Errorf("SOURCE is required")
	}
	if row.OverflowSizeMB < 0 {
		return validatedJob{}, fmt.Errorf("OVERFLOW_SIZE_MB cannot be negative")
	}
	if jobType == jobTypeBackup && row.OverflowSizeMB > 0 && strings.TrimSpace(row.OverflowDestination) == "" {
		return validatedJob{}, fmt.Errorf("OVERFLOW_DESTINATION is required when OVERFLOW_SIZE_MB is set")
	}

	sourceRoot, err := resolvePath(inputDir, row.Source)
	if err != nil {
		return validatedJob{}, fmt.Errorf("resolve SOURCE: %w", err)
	}
	info, err := os.Stat(sourceRoot)
	if err != nil {
		return validatedJob{}, fmt.Errorf("stat SOURCE %s: %w", sourceRoot, err)
	}
	if !info.IsDir() {
		return validatedJob{}, fmt.Errorf("SOURCE is not a directory: %s", sourceRoot)
	}
	if err := rejectRootLink("SOURCE", sourceRoot); err != nil {
		return validatedJob{}, err
	}

	outputOverride := strings.TrimSpace(outputDir) != ""
	outputBase := strings.TrimSpace(outputDir)
	if !outputOverride {
		outputBase = filepath.Join(filepath.Dir(filepath.Clean(inputDir)), "output")
	}
	outputBase, err = resolvePath(inputDir, outputBase)
	if err != nil {
		return validatedJob{}, fmt.Errorf("resolve output directory: %w", err)
	}

	jobKey := safePathComponent(row.ID)
	if jobKey == "" {
		return validatedJob{}, fmt.Errorf("ID cannot be converted to a safe path component")
	}
	if isWindowsReserved(jobKey) {
		jobKey = "_" + jobKey
	}
	currentRoot := ""
	if strings.TrimSpace(row.Destination) == "" {
		if jobType == jobTypeCompare {
			return validatedJob{}, fmt.Errorf("DESTINATION is required for compare jobs")
		}
		currentRoot = filepath.Join(outputBase, "mirrors", jobKey)
	} else {
		currentRoot, err = requireAbsolutePath("DESTINATION", row.Destination)
		if err != nil {
			return validatedJob{}, err
		}
	}
	if err := validateTargetDirectory("DESTINATION", currentRoot); err != nil {
		return validatedJob{}, err
	}
	if err := rejectRootLink("DESTINATION", currentRoot); err != nil {
		return validatedJob{}, err
	}

	overflowRoot := ""
	if strings.TrimSpace(row.OverflowDestination) != "" {
		overflowRoot, err = requireAbsolutePath("OVERFLOW_DESTINATION", row.OverflowDestination)
		if err != nil {
			return validatedJob{}, err
		}
		if err := validateTargetDirectory("OVERFLOW_DESTINATION", overflowRoot); err != nil {
			return validatedJob{}, err
		}
		if err := rejectRootLink("OVERFLOW_DESTINATION", overflowRoot); err != nil {
			return validatedJob{}, err
		}
	}

	locations := resolveTableLocations(inputDir, runCfg)
	ignorePath, err := resolveIgnorePath(inputDir, locations, runCfg, row.Ignore)
	if err != nil {
		return validatedJob{}, err
	}
	ignoreRel := ""
	if ignorePath != "" {
		rel, relErr := filepath.Rel(sourceRoot, ignorePath)
		if relErr == nil && !pathEscapes(rel) {
			ignoreRel = filepath.ToSlash(rel)
		}
	}

	logRoot := currentRoot + ".appMirror.log"
	if outputOverride {
		sourceName := filepath.Base(filepath.Clean(sourceRoot))
		logRoot = filepath.Join(outputBase, sourceName+".log")
	}
	paths := []struct {
		name string
		path string
	}{
		{"SOURCE", sourceRoot},
		{"DESTINATION", currentRoot},
		{"OVERFLOW_DESTINATION", overflowRoot},
		{"log directory", logRoot},
	}
	for i := 0; i < len(paths); i++ {
		if paths[i].path == "" {
			continue
		}
		for j := i + 1; j < len(paths); j++ {
			if paths[j].path == "" {
				continue
			}
			if pathsOverlap(paths[i].path, paths[j].path) {
				return validatedJob{}, fmt.Errorf("%s and %s overlap: %s / %s", paths[i].name, paths[j].name, paths[i].path, paths[j].path)
			}
		}
	}

	return validatedJob{
		Row:          row,
		JobType:      jobType,
		SourceRoot:   sourceRoot,
		CurrentRoot:  currentRoot,
		OutputBase:   outputBase,
		LogRoot:      logRoot,
		OverflowRoot: overflowRoot,
		IgnorePath:   ignorePath,
		IgnoreRel:    ignoreRel,
		JobKey:       jobKey,
	}, nil
}

func runValidatedJob(runCfg runSettings, job validatedJob, requestedLabel string) error {
	now := time.Now()
	runID := newBackupRunID()
	archiveLabel := requestedLabel
	if archiveLabel == "" {
		archiveLabel = runID
	}
	reportPath := filepath.Join(job.LogRoot, "log_detailed.md")
	backupInfoPath := filepath.Join(job.LogRoot, "log_brief.csv")
	archiveRoot := filepath.Join(job.LogRoot, archiveLabel)
	addedRoot := filepath.Join(archiveRoot, "added")
	deletedRoot := filepath.Join(archiveRoot, "deleted")
	modifiedRoot := filepath.Join(archiveRoot, "modified")

	if err := os.MkdirAll(job.LogRoot, 0o755); err != nil {
		return err
	}
	releaseLocks, err := acquireJobLocks(job)
	if err != nil {
		return err
	}
	defer releaseLocks()
	if err := os.Mkdir(archiveRoot, 0o755); err != nil {
		return fmt.Errorf("create archive %s: %w", archiveRoot, err)
	}

	matcher, err := loadIgnoreMatcher(job.SourceRoot, job.IgnorePath)
	if err != nil {
		return err
	}
	srcFiles, srcSkipped, ignoredActions, sourceDirs, err := scanSource(job.SourceRoot, matcher, job.IgnoreRel)
	if err != nil {
		return err
	}
	currentFiles, currentSkipped, err := scanCurrent(job.CurrentRoot)
	if err != nil {
		return err
	}
	currentFiles = filterIgnoredFiles(job.SourceRoot, currentFiles, ignoredActions)
	srcFiles, currentFiles = filterSkippedFiles(srcFiles, currentFiles, srcSkipped, currentSkipped)

	reportSourceFiles, reportCurrentFiles := srcFiles, currentFiles
	if job.JobType == jobTypeBackup && job.Row.OverflowSizeMB > 0 {
		reportSourceFiles, reportCurrentFiles = filterOverflowFiles(srcFiles, currentFiles, job.Row.OverflowSizeMB)
	}
	changes := diffTrees(reportSourceFiles, reportCurrentFiles)
	maxDiffBytes := runCfg.parameterInt("max_diff_mb", 1) * 1024 * 1024
	reportTitle := fmt.Sprintf("%s_%s", now.Format("20060102"), archiveLabel)
	fullDetail := runCfg.parameterBool("initial_detail", true)
	report := buildReport(reportTitle, now, job.SourceRoot, job.CurrentRoot, reportPath, changes, maxDiffBytes, fullDetail)

	added, modified, removed := countChanges(changes)
	fmt.Printf("run: %s\n", job.Row.ID)
	fmt.Printf("type: %s\n", job.JobType)
	fmt.Printf("source: %s\n", job.SourceRoot)
	fmt.Printf("destination: %s\n", job.CurrentRoot)
	fmt.Printf("changes: +%d ~%d -%d (total %d)\n", added, modified, removed, len(changes))

	actions := ignoredActions
	if job.JobType == jobTypeCompare {
		actions = append(actions, briefEntriesFromChanges(job.SourceRoot, job.CurrentRoot, changes)...)
	} else {
		if err := ensureScannedDirs(job.CurrentRoot, sourceDirs); err != nil {
			return recordFailure(reportPath, backupInfoPath, archiveRoot, runID, now, actions, err)
		}
		syncActions, err := syncCurrentWithPolicy(job.SourceRoot, job.CurrentRoot, addedRoot, deletedRoot, modifiedRoot, job.OverflowRoot, srcFiles, currentFiles, job.Row.OverflowSizeMB)
		actions = append(actions, syncActions...)
		if err != nil {
			return recordFailure(reportPath, backupInfoPath, archiveRoot, runID, now, actions, err)
		}
	}

	if err := appendChangelog(reportPath, report); err != nil {
		return recordFailure(reportPath, backupInfoPath, archiveRoot, runID, now, actions, err)
	}
	if err := writeBackupInfo(backupInfoPath, runID, now, actions); err != nil {
		return recordFailure(reportPath, backupInfoPath, archiveRoot, runID, now, actions, err)
	}
	if err := appendChangelog(filepath.Join(archiveRoot, "log_detailed.md"), report); err != nil {
		return recordFailure(reportPath, backupInfoPath, archiveRoot, runID, now, actions, err)
	}
	if err := writeBackupInfo(filepath.Join(archiveRoot, "log_brief.csv"), runID, now, actions); err != nil {
		return recordFailure(reportPath, backupInfoPath, archiveRoot, runID, now, actions, err)
	}
	fmt.Printf("report saved: %s\n", reportPath)
	fmt.Printf("backup info saved: %s\n", backupInfoPath)
	return nil
}

func recordFailure(reportPath, backupInfoPath, archiveRoot, runID string, now time.Time, actions []backupEntry, runErr error) error {
	failureActions := append(append([]backupEntry(nil), actions...), backupEntry{Status: "failed"})
	if logErr := writeFailureLogs(reportPath, backupInfoPath, archiveRoot, runID, now, runErr, failureActions); logErr != nil {
		return fmt.Errorf("%w; additionally failed to write failure logs: %v", runErr, logErr)
	}
	return runErr
}

func writeFailureLogs(reportPath, backupInfoPath, archiveRoot, runID string, now time.Time, runErr error, actions []backupEntry) error {
	var report strings.Builder
	fmt.Fprintf(&report, "# Failed appMirror run\n\n- Time: %s\n- Error: %s\n\nRecorded actions before failure: %d\n", now.Format(time.RFC3339), runErr, len(actions))
	for _, action := range actions {
		fmt.Fprintf(&report, "- `%s` → `%s`: %s\n", action.Src, action.Dst, action.Status)
	}
	errs := []error{
		appendChangelog(reportPath, report.String()),
		writeBackupInfo(backupInfoPath, runID, now, actions),
		appendChangelog(filepath.Join(archiveRoot, "log_detailed.md"), report.String()),
		writeBackupInfo(filepath.Join(archiveRoot, "log_brief.csv"), runID, now, actions),
	}
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func acquireRunLock(logRoot string) (func(), error) {
	path := filepath.Join(logRoot, ".appMirror.lock")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if os.IsExist(err) {
			return nil, fmt.Errorf("another run appears to be active; lock file exists: %s", path)
		}
		return nil, err
	}
	_, writeErr := fmt.Fprintf(file, "pid=%d\ncreated=%s\n", os.Getpid(), time.Now().Format(time.RFC3339Nano))
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		if writeErr != nil {
			return nil, writeErr
		}
		return nil, closeErr
	}
	return func() {
		_ = os.Remove(path)
	}, nil
}

var userLockRoot = func() (string, error) {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cacheDir, "appMirror", "locks"), nil
}

func acquireJobLocks(job validatedJob) (func(), error) {
	releaseLog, err := acquireRunLock(job.LogRoot)
	if err != nil {
		return nil, err
	}
	lockDir, err := userLockRoot()
	if err != nil {
		releaseLog()
		return nil, err
	}
	if err := os.MkdirAll(lockDir, 0o755); err != nil {
		releaseLog()
		return nil, err
	}
	paths := []string{job.SourceRoot, job.CurrentRoot, job.OverflowRoot}
	unique := make(map[string]string, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		unique[normalizePathKey(path)] = path
	}
	keys := make([]string, 0, len(unique))
	for key := range unique {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	releases := []func(){releaseLog}
	for _, key := range keys {
		sum := sha256.Sum256([]byte(key))
		name := hex.EncodeToString(sum[:]) + ".lock"
		release, err := acquirePathLock(filepath.Join(lockDir, name), unique[key])
		if err != nil {
			for i := len(releases) - 1; i >= 0; i-- {
				releases[i]()
			}
			return nil, err
		}
		releases = append(releases, release)
	}
	return func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}, nil
}

func acquirePathLock(path, protectedPath string) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if os.IsExist(err) {
			return nil, fmt.Errorf("another appMirror process is using path %s (lock %s)", protectedPath, path)
		}
		return nil, err
	}
	_, writeErr := fmt.Fprintf(file, "path=%s\npid=%d\ncreated=%s\n", protectedPath, os.Getpid(), time.Now().Format(time.RFC3339Nano))
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		if writeErr != nil {
			return nil, writeErr
		}
		return nil, closeErr
	}
	return func() {
		_ = os.Remove(path)
	}, nil
}

func resolveIgnorePath(inputDir string, locations []string, cfg runSettings, specified string) (string, error) {
	name := strings.TrimSpace(specified)
	if name == "" {
		name = strings.TrimSpace(cfg.Filenames["ignoreRules"])
	}
	if name == "" {
		return "", nil
	}
	if path, err := findTableFile(inputDir, locations, name); err == nil {
		return path, nil
	} else if !errors.Is(err, errTableNotFound) {
		return "", err
	}
	path, err := resolvePath(inputDir, name)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("ignore rules not found: %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("ignore rules path is not a file: %s", path)
	}
	return path, nil
}

func requireAbsolutePath(name, value string) (string, error) {
	value = strings.TrimSpace(value)
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("%s must be an absolute path: %s", name, value)
	}
	path, err := filepath.Abs(value)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", name, err)
	}
	return path, nil
}

func validateTargetDirectory(name, path string) error {
	info, err := os.Stat(path)
	if err == nil && !info.IsDir() {
		return fmt.Errorf("%s is not a directory: %s", name, path)
	}
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("stat %s %s: %w", name, path, err)
	}
	return nil
}

func rejectRootLink(name, path string) error {
	volume := filepath.VolumeName(path)
	rest := strings.TrimPrefix(path, volume)
	rest = strings.TrimLeft(rest, string(filepath.Separator)+"/")
	current := volume
	if volume != "" {
		current += string(filepath.Separator)
	} else if filepath.IsAbs(path) {
		current = string(filepath.Separator)
	}
	for _, component := range strings.Split(rest, string(filepath.Separator)) {
		if component == "" {
			continue
		}
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return fmt.Errorf("inspect %s path %s: %w", name, current, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s root contains a symlink or junction at %s", name, current)
		}
	}
	return nil
}

func validateArchiveLabel(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	safe := safePathComponent(s)
	if safe != s {
		return "", fmt.Errorf("archive label contains unsupported characters: %q", s)
	}
	if isWindowsReserved(s) {
		return "", fmt.Errorf("archive label is reserved on Windows: %q", s)
	}
	return s, nil
}

func isWindowsReserved(s string) bool {
	if strings.EqualFold(s, "con") || strings.EqualFold(s, "prn") || strings.EqualFold(s, "aux") || strings.EqualFold(s, "nul") {
		return true
	}
	for _, prefix := range []string{"COM", "LPT"} {
		if len(s) == 4 && strings.EqualFold(s[:3], prefix) && s[3] >= '1' && s[3] <= '9' {
			return true
		}
	}
	return false
}

func safePathComponent(s string) string {
	s = strings.TrimSpace(s)
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == '-', r == '_':
			return r
		default:
			return '_'
		}
	}, s)
}

func normalizeJobType(s string) (string, error) {
	switch strings.TrimSpace(strings.ToLower(s)) {
	case "", jobTypeBackup:
		return jobTypeBackup, nil
	case jobTypeCompare:
		return jobTypeCompare, nil
	default:
		return "", fmt.Errorf("TYPE must be %q or %q, got %q", jobTypeBackup, jobTypeCompare, s)
	}
}

func pathsOverlap(a, b string) bool {
	return pathInsideOrEqual(a, b) || pathInsideOrEqual(b, a)
}

func pathInsideOrEqual(parent, child string) bool {
	parent = canonicalPath(parent)
	child = canonicalPath(child)
	if strings.EqualFold(parent, child) {
		return true
	}
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && !pathEscapes(rel)
}

func canonicalPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	candidate := filepath.Clean(abs)
	for {
		if resolved, err := filepath.EvalSymlinks(candidate); err == nil {
			if rel, relErr := filepath.Rel(candidate, abs); relErr == nil {
				return filepath.Clean(filepath.Join(resolved, rel))
			}
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			break
		}
		candidate = parent
	}
	return filepath.Clean(abs)
}

func normalizePathKey(path string) string {
	return strings.ToLower(filepath.Clean(canonicalPath(path)))
}

func pathEscapes(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func briefEntriesFromChanges(sourceRoot, currentRoot string, changes []changeEntry) []backupEntry {
	entries := make([]backupEntry, 0, len(changes))
	for _, ch := range changes {
		switch ch.Kind {
		case changeAdded:
			rel := ch.Current.RelPath
			entries = append(entries, backupEntry{Src: filepath.Join(sourceRoot, filepath.FromSlash(rel)), Dst: filepath.Join(currentRoot, filepath.FromSlash(rel)), Status: "added"})
		case changeModified:
			rel := ch.Current.RelPath
			entries = append(entries, backupEntry{Src: filepath.Join(sourceRoot, filepath.FromSlash(rel)), Dst: filepath.Join(currentRoot, filepath.FromSlash(rel)), Status: "modified"})
		case changeRemoved:
			dst := filepath.Join(currentRoot, filepath.FromSlash(ch.Previous.RelPath))
			entries = append(entries, backupEntry{Src: dst, Dst: dst, Status: "removed"})
		}
	}
	return entries
}

func filterIgnoredFiles(sourceRoot string, files map[string]*fileRecord, actions []backupEntry) map[string]*fileRecord {
	ignored := make([]struct {
		path  string
		isDir bool
	}, 0, len(actions))
	for _, action := range actions {
		rel, err := filepath.Rel(sourceRoot, action.Src)
		if err == nil && !pathEscapes(rel) {
			ignored = append(ignored, struct {
				path  string
				isDir bool
			}{filepath.ToSlash(rel), action.Status == "ignored-dir"})
		}
	}
	filtered := make(map[string]*fileRecord, len(files))
	for rel, record := range files {
		skip := false
		for _, item := range ignored {
			if rel == item.path || item.isDir && strings.HasPrefix(rel, item.path+"/") {
				skip = true
				break
			}
		}
		if !skip {
			filtered[rel] = record
		}
	}
	return filtered
}

func filterOverflowFiles(srcFiles, currentFiles map[string]*fileRecord, overflowSizeMB int64) (map[string]*fileRecord, map[string]*fileRecord) {
	limit := overflowSizeMB * 1024 * 1024
	overLimit := make(map[string]struct{})
	for rel, record := range srcFiles {
		if record.Size > limit {
			overLimit[rel] = struct{}{}
		}
	}
	filter := func(files map[string]*fileRecord) map[string]*fileRecord {
		out := make(map[string]*fileRecord, len(files))
		for rel, record := range files {
			if _, skip := overLimit[rel]; !skip {
				out[rel] = record
			}
		}
		return out
	}
	return filter(srcFiles), filter(currentFiles)
}

func filterSkippedFiles(srcFiles, currentFiles map[string]*fileRecord, maps ...map[string]string) (map[string]*fileRecord, map[string]*fileRecord) {
	skipped := mergeSkippedPaths(maps...)
	return filterFilesBySkipped(srcFiles, skipped), filterFilesBySkipped(currentFiles, skipped)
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
	for rel, record := range files {
		skip := false
		for skippedPath := range skipped {
			if rel == skippedPath || strings.HasPrefix(rel, skippedPath+"/") {
				skip = true
				break
			}
		}
		if !skip {
			filtered[rel] = record
		}
	}
	return filtered
}
