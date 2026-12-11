package backupchangelog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadBackupJobsCSVRejectsDuplicateHeaders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.csv")
	if err := os.WriteFile(path, []byte("ID,SOURCE,DESTINATION,id\n1,a,b,2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := readBackupJobsCSV(path)
	if err == nil || !strings.Contains(err.Error(), "duplicate column") {
		t.Fatalf("expected duplicate column error, got %v", err)
	}
}

func TestReadBackupJobsCSVRejectsNegativeOverflow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.csv")
	if err := os.WriteFile(path, []byte("ID,SOURCE,DESTINATION,OVERFLOW_SIZE_MB\n1,a,b,-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := readBackupJobsCSV(path)
	if err == nil || !strings.Contains(err.Error(), "cannot be negative") {
		t.Fatalf("expected negative overflow error, got %v", err)
	}
}

func TestValidateRunSettingsRejectsUnknownParameter(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "runsettings.yaml")
	if err := os.WriteFile(path, []byte("parameters:\n  unknown_value: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := loadRunSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateRunSettings(cfg); err == nil || !strings.Contains(err.Error(), "unknown run parameter") {
		t.Fatalf("expected unknown parameter error, got %v", err)
	}
}

func TestLoadRunSettingsRejectsUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runsettings.yaml")
	if err := os.WriteFile(path, []byte("unknown: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := loadRunSettings(path)
	if err == nil || !strings.Contains(err.Error(), "field unknown not found") {
		t.Fatalf("expected unknown YAML field error, got %v", err)
	}
}

func TestLoadRunSettingsRejectsCaseDuplicateParameters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runsettings.yaml")
	if err := os.WriteFile(path, []byte("parameters:\n  max_diff_mb: 1\n  MAX_DIFF_MB: 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := loadRunSettings(path)
	if err == nil || !strings.Contains(err.Error(), "duplicate keys") {
		t.Fatalf("expected duplicate parameter error, got %v", err)
	}
}
