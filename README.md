# appMirror

Minimal Go app that:

1. scans a source directory
2. applies gitignore-like ignore rules
3. mirrors matched files into a destination
4. writes a changelog

## Layout

```text
appMirror/
  main.go
  internal/
    app.go
    config.go
    files.go
    report.go
    types.go
  input/
    runsettings/
      runsettings.yaml
    tables/
      BackupJobs.csv
      rules.gitignore
```

`filenames.ignoreRules` defaults to `rules.gitignore` and is resolved through `tableLocations`.
`filenames.jobList` points to the CSV job list file.
`TYPE` in `BackupJobs.csv` can be `backup` or `compare`; compare jobs only report differences and do not copy files.
`parameters.max_diff_mb` and `parameters.initial_detail` live in `input/runsettings/runsettings.yaml`. Set `initial_detail: false` to skip the full file-by-file changelog on the first run; later runs append full detail.
`OVERFLOW_SIZE_MB` and `OVERFLOW_DESTINATION` in `BackupJobs.csv` control overflow handling; overflow files are copied flat into that directory, and existing same-name files are skipped.
When a file is added, it is copied into `<output-dir>/<source>.log/<YYYYMMDD>_<name>/added/` with the source folder structure. When a file is modified, the original is copied as-is and the new version is copied as `name_modified.ext` into `<output-dir>/<source>.log/<YYYYMMDD>_<name>/modified/`, preserving the source folder structure. When a file is removed, the old version is copied into `<output-dir>/<source>.log/<YYYYMMDD>_<name>/deleted/`, preserving the source folder structure too. Each run folder also contains a run-scoped `log_brief.csv` and `log_detailed.md`.
`DESTINATION` is the actual backup/compare target. For `backup`, it may be empty and will default to the output root. For `compare`, it is required.

## Usage

1. Fill in `input/tables/JobList.csv`
2. Run:

```bash
go run .
```

Use `-run` to select a row by `ID`. Use `-name` to label the `.log` archive folder instead of the run id.
Use `-input-dir` and `-output-dir` to override the input/output roots. If `DESTINATION` is empty, the app writes into the `output-dir` root.
Example:

```bash
go run . -run 1 -name testing -input-dir C:\path\to\inputs -output-dir C:\path\to\backup
```

The app also writes a single `log_brief.csv` under `<target>.log/`, appending one row per backup action. The first column is an auto-increment `run_id`.
