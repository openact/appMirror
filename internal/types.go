package backupchangelog

import (
	"io/fs"
	"time"
)

type fileRecord struct {
	Path    string
	RelPath string
	Hash    string
	Size    int64
	Mode    fs.FileMode
	ModTime time.Time
	IsText  bool
}

type changeKind string

const (
	changeAdded    changeKind = "added"
	changeModified changeKind = "modified"
	changeRemoved  changeKind = "removed"
)

const (
	jobTypeBackup  = "backup"
	jobTypeCompare = "compare"
)

type runSettings struct {
	FileLocations map[string][]string `yaml:"fileLocations"`
	Filenames     map[string]string   `yaml:"filenames"`
	Parameters    map[string]any      `yaml:"parameters"`
}

type extractionRow struct {
	ID                  string
	Type                string
	Source              string
	Destination         string
	Ignore              string
	OverflowSizeMB      int64
	OverflowDestination string
}

type validatedJob struct {
	Row          extractionRow
	JobType      string
	SourceRoot   string
	CurrentRoot  string
	OutputBase   string
	LogRoot      string
	OverflowRoot string
	IgnorePath   string
	IgnoreRel    string
	JobKey       string
}

type changeEntry struct {
	Kind     changeKind
	Current  *fileRecord
	Previous *fileRecord
}

type backupEntry struct {
	Src    string
	Dst    string
	Status string
}
