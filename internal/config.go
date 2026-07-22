package backupchangelog

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/openact/kit/finder"
	"gopkg.in/yaml.v3"
)

func loadRunSettings(configPath string) (runSettings, string, error) {
	if configPath == "" {
		return runSettings{}, ".", nil
	}
	absPath, err := filepath.Abs(configPath)
	if err != nil {
		return runSettings{}, "", err
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			return runSettings{}, filepath.Dir(filepath.Dir(absPath)), nil
		}
		return runSettings{}, "", err
	}
	var cfg runSettings
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return runSettings{}, "", err
	}
	return cfg, filepath.Dir(filepath.Dir(absPath)), nil
}

func (cfg runSettings) parameterInt(name string, fallback int64) int64 {
	if cfg.Parameters != nil {
		if v, ok := cfg.Parameters[name]; ok {
			if n, ok := asInt64(v); ok {
				return n
			}
		}
	}
	switch strings.ToLower(name) {
	case "max_diff_mb":
		if cfg.MaxDiffMB != 0 {
			return cfg.MaxDiffMB
		}
	case "initial_detail":
		// handled by parameterBool
	}
	return fallback
}

func (cfg runSettings) parameterBool(name string, fallback bool) bool {
	if cfg.Parameters != nil {
		if v, ok := cfg.Parameters[name]; ok {
			if b, ok := v.(bool); ok {
				return b
			}
			if s, ok := v.(string); ok {
				if parsed, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
					return parsed
				}
			}
		}
	}
	switch strings.ToLower(name) {
	case "initial_detail":
		return cfg.InitialDetail
	}
	return fallback
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint:
		return int64(n), true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		return int64(n), true
	case float32:
		return int64(n), true
	case float64:
		return int64(n), true
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func loadBackupJobRow(inputDir string, cfg runSettings, runID string) (extractionRow, error) {
	stem := "JobList"
	if v := cfg.Filenames["jobList"]; strings.TrimSpace(v) != "" {
		stem = strings.TrimSpace(v)
	} else if v := cfg.Filenames["extractions"]; strings.TrimSpace(v) != "" {
		stem = strings.TrimSpace(v)
	}
	locations := resolveTableLocations(inputDir, cfg)

	csvPath, err := findTableFile(inputDir, locations, stem+".csv")
	if err != nil {
		return extractionRow{}, err
	}
	rows, err := readBackupJobsCSV(csvPath)
	if err != nil {
		return extractionRow{}, err
	}
	if len(rows) == 0 {
		return extractionRow{}, fmt.Errorf("no rows in %s", csvPath)
	}
	if strings.TrimSpace(runID) == "" {
		return rows[0], nil
	}
	for _, row := range rows {
		if strings.EqualFold(strings.TrimSpace(row.ID), runID) {
			return row, nil
		}
	}
	return extractionRow{}, fmt.Errorf("run id %q not found in %s", runID, csvPath)
}

func findTableFile(inputDir string, locations []string, filename string) (string, error) {
	if path, err := finder.FindFileInPaths(filename, locations); err == nil {
		return path, nil
	}
	return "", fmt.Errorf("table %s not found in %v", filename, locations)
}

func resolveTableLocations(inputDir string, cfg runSettings) []string {
	locations := cfg.FileLocations["tableLocations"]
	if len(locations) == 0 {
		locations = []string{"tables"}
	}
	resolved := make([]string, 0, len(locations))
	for _, loc := range locations {
		loc = strings.TrimSpace(loc)
		if loc == "" {
			continue
		}
		path, err := resolvePath(inputDir, loc)
		if err != nil {
			continue
		}
		resolved = append(resolved, path)
	}
	return resolved
}

func readBackupJobsCSV(path string) ([]extractionRow, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	r := csv.NewReader(f)
	r.FieldsPerRecord = -1

	headers, err := r.Read()
	if err != nil {
		return nil, err
	}
	index := make(map[string]int, len(headers))
	for i, h := range headers {
		index[strings.ToUpper(strings.TrimSpace(h))] = i
	}

	need := []string{"ID", "SOURCE", "DESTINATION"}
	for _, key := range need {
		if _, ok := index[key]; !ok {
			return nil, fmt.Errorf("missing required column %q in %s", key, path)
		}
	}

	var rows []extractionRow
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(rec) == 0 {
			continue
		}
		row := extractionRow{
			ID:                  getCSVValue(rec, index, "ID"),
			Type:                getCSVValue(rec, index, "TYPE"),
			Source:              getCSVValue(rec, index, "SOURCE"),
			Destination:         getCSVValue(rec, index, "DESTINATION"),
			Ignore:              getCSVValue(rec, index, "IGNORE"),
			OverflowDestination: getCSVValue(rec, index, "OVERFLOW_DESTINATION"),
		}
		if v := strings.TrimSpace(getCSVValue(rec, index, "OVERFLOW_SIZE_MB")); v != "" {
			mb, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("parse OVERFLOW_SIZE_MB %q: %w", v, err)
			}
			row.OverflowSizeMB = mb
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func getCSVValue(rec []string, index map[string]int, key string) string {
	pos, ok := index[key]
	if !ok || pos >= len(rec) {
		return ""
	}
	return strings.TrimSpace(rec[pos])
}

func resolvePath(baseDir, p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if filepath.IsAbs(p) {
		return filepath.Abs(p)
	}
	return filepath.Abs(filepath.Join(baseDir, p))
}
