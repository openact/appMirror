# appMirror Manual

`appMirror` backs up or compares a source tree based on `input/tables/JobList.csv`.

## Files

- `input/runsettings/runsettings.yaml`
- `input/tables/JobList.csv`
- `input/tables/rules.gitignore`

## Run settings

`input/runsettings/runsettings.yaml`

- `parameters.max_diff_mb`: max inline diff size in MB
- `parameters.initial_detail`: whether the first detailed report includes full file diffs
- `filenames.jobList`: job list CSV name stem
- `filenames.ignoreRules`: ignore rules file stem

## Job list

`JobList.csv` columns:

- `ID`
- `TYPE`
- `SOURCE`
- `DESTINATION`
- `IGNORE`
- `OVERFLOW_SIZE_MB`
- `OVERFLOW_DESTINATION`

`SOURCE` may be relative to `input-dir`. `DESTINATION` and `OVERFLOW_DESTINATION` must be absolute paths, and `OVERFLOW_DESTINATION` cannot be inside `DESTINATION`. `OVERFLOW_SIZE_MB` and `OVERFLOW_DESTINATION` in `BackupJobs.csv` control overflow handling; overflow files keep source folder structure under that directory, existing same-path files are skipped, and overflow files are omitted from the main `added` / `modified` / `removed` diff sections.

`TYPE` values:

- `backup`
- `compare`

## CLI

```bash
go run . -run 1 -name testing -input-dir C:\path\to\inputs -output-dir C:\path\to\output
```

- `-run`: select a job by `ID`; leave it empty to run every job in CSV order. Jobs run serially and stop on the first error.
- `-name`: label the run archive folder
- `-input-dir`: input root
- `-output-dir`: output root for logs

## Behavior

### backup

- Compares `SOURCE` to `DESTINATION`
- Copies new files to the target
- Updates modified files
- Removes missing files from the target
- Archives per-run file snapshots under `output-dir\<source>.log\<run_id or name>\`

If `DESTINATION` is empty, backup uses the output root as the target base. If provided, it must be an absolute path.

### compare

- Compares `SOURCE` to `DESTINATION`
- Does not copy or remove files
- Writes the same diff-style report and brief log snapshot

`DESTINATION` is required for compare jobs and must be absolute.

## Outputs

Under `output-dir\<source>.log\<run_id or name>\`:

- `log_detailed.md`
- `log_brief.csv`
- `added\`
- `modified\`
- `deleted\`

## Notes

- `added` and `modified` keep source folder structure.
- `deleted` keeps source folder structure.
- `modified` stores the original as-is and the new file as `name_modified.ext`.
- overflow files are handled only for `backup` jobs and are omitted from the main `added` / `modified` / `removed` sections.
