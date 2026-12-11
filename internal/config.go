package backupchangelog

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

func loadRunSettings(configPath string) (runSettings, string, error) {
	if configPath == "" {
		return runSettings{}, "", fmt.Errorf("config path is required")
	}
	absPath, err := filepath.Abs(configPath)
	if err != nil {
		return runSettings{}, "", err
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return runSettings{}, "", fmt.Errorf("read run settings %s: %w", absPath, err)
	}
	var cfg runSettings
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return runSettings{}, "", fmt.Errorf("parse run settings %s: %w", absPath, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err == nil {
		return runSettings{}, "", fmt.Errorf("parse run settings %s: multiple YAML documents are not supported", absPath)
	} else if !errors.Is(err, io.EOF) {
		return runSettings{}, "", fmt.Errorf("parse run settings %s: %w", absPath, err)
	}
	normalized := make(map[string]any, len(cfg.Parameters))
	for name, value := range cfg.Parameters {
		key := strings.ToLower(strings.TrimSpace(name))
		if _, exists := normalized[key]; exists {
			return runSettings{}, "", fmt.Errorf("parameters contains duplicate keys after case normalization: %q", name)
		}
		normalized[key] = value
	}
	cfg.Parameters = normalized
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
		if uint64(n) > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		if n > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func loadBackupJobRows(inputDir string, cfg runSettings) ([]extractionRow, error) {
	stem := "JobList"
	if v := cfg.Filenames["jobList"]; strings.TrimSpace(v) != "" {
		stem = strings.TrimSpace(v)
	} else if v := cfg.Filenames["extractions"]; strings.TrimSpace(v) != "" {
		stem = strings.TrimSpace(v)
	}
	locations := resolveTableLocations(inputDir, cfg)

	csvPath, err := findTableFile(inputDir, locations, stem+".csv")
	if err != nil {
		return nil, err
	}
	rows, err := readBackupJobsCSV(csvPath)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("no rows in %s", csvPath)
	}
	seen := make(map[string]int, len(rows))
	for i := range rows {
		id := strings.TrimSpace(rows[i].ID)
		if id == "" {
			return nil, fmt.Errorf("row %d has an empty ID in %s", i+2, csvPath)
		}
		key := strings.ToLower(id)
		if previous, ok := seen[key]; ok {
			return nil, fmt.Errorf("duplicate job ID %q in rows %d and %d of %s", id, previous, i+2, csvPath)
		}
		seen[key] = i + 2
		rows[i].ID = id
	}
	return rows, nil
}

var errTableNotFound = errors.New("table not found")

func findTableFile(inputDir string, locations []string, filename string) (string, error) {
	for _, location := range locations {
		path := filepath.Join(location, filename)
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			return path, nil
		}
		if err != nil && !os.IsNotExist(err) {
			return "", fmt.Errorf("stat table %s: %w", path, err)
		}
	}
	return "", fmt.Errorf("%w: table %s in %v", errTableNotFound, filename, locations)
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
		key := strings.ToUpper(strings.TrimSpace(h))
		if key == "" {
			continue
		}
		if previous, ok := index[key]; ok {
			return nil, fmt.Errorf("duplicate column %q at positions %d and %d in %s", key, previous+1, i+1, path)
		}
		index[key] = i
	}

	need := []string{"ID", "SOURCE", "DESTINATION"}
	for _, key := range need {
		if _, ok := index[key]; !ok {
			return nil, fmt.Errorf("missing required column %q in %s", key, path)
		}
	}

	var rows []extractionRow
	rowNumber := 1
	for {
		rec, err := r.Read()
		rowNumber++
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
			if mb < 0 {
				return nil, fmt.Errorf("OVERFLOW_SIZE_MB cannot be negative on row %d", rowNumber)
			}
			row.OverflowSizeMB = mb
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func validateRunSettings(cfg runSettings) error {
	maxDiffMB := cfg.parameterInt("max_diff_mb", 1)
	if maxDiffMB <= 0 {
		return fmt.Errorf("parameters.max_diff_mb must be greater than zero")
	}
	locations := cfg.FileLocations["tableLocations"]
	for _, location := range locations {
		if strings.TrimSpace(location) == "" {
			return fmt.Errorf("fileLocations.tableLocations cannot contain blank entries")
		}
	}
	for name := range cfg.FileLocations {
		if name != "tableLocations" {
			return fmt.Errorf("unknown file location group %q", name)
		}
	}
	for name := range cfg.Filenames {
		switch name {
		case "jobList", "extractions", "ignoreRules":
		default:
			return fmt.Errorf("unknown filenames entry %q", name)
		}
	}
	for name := range cfg.Parameters {
		switch name {
		case "max_diff_mb", "initial_detail":
		default:
			return fmt.Errorf("unknown run parameter %q", name)
		}
	}
	if raw, ok := cfg.Parameters["max_diff_mb"]; ok {
		if _, valid := asInt64(raw); !valid {
			return fmt.Errorf("parameters.max_diff_mb must be an integer")
		}
	}
	if raw, ok := cfg.Parameters["initial_detail"]; ok {
		switch v := raw.(type) {
		case bool:
		case string:
			if _, err := strconv.ParseBool(strings.TrimSpace(v)); err != nil {
				return fmt.Errorf("parameters.initial_detail must be a boolean: %w", err)
			}
		default:
			return fmt.Errorf("parameters.initial_detail must be a boolean")
		}
	}
	return nil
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
