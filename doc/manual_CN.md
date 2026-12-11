# appMirror 用户手册

## 运行前提

- Go 1.26.5 或兼容版本。
- 已根据下文配置 YAML 和 JobList CSV。

## 1. 用途

`appMirror` 根据 `JobList.csv` 执行目录任务：

- `compare`：只比较源目录和目标目录，不修改业务文件。
- `backup`：把源目录同步到目标目录，并保存本次新增、修改、删除的历史副本。

每次任务都会生成 Markdown 详细记录和 CSV 简要记录。

## 2. 目录结构

```text
appMirror\
  main.go
  internal\
  input\
    runsettings\
      runsettings.yaml
    tables\
      JobList.csv
      rules.gitignore
  doc\
    manual_CN.md
    technical_CN.md
```

## 3. 运行配置

文件：`input\runsettings\runsettings.yaml`

```yaml
parameters:
  max_diff_mb: 1
  initial_detail: false

fileLocations:
  tableLocations:
    - tables

filenames:
  jobList: JobList
  ignoreRules: rules.gitignore
```

### 参数

- `parameters.max_diff_mb`：允许内联 diff 的单文件最大大小，单位为 MB，必须大于 0。
- `parameters.initial_detail`：
  - `true`：变化文件包含 inline diff。
  - `false`：仍列出每个变化文件，但不显示 inline diff。
- `fileLocations.tableLocations`：CSV 和 ignore 规则的搜索目录，相对于 `-input-dir`。
- `filenames.jobList`：JobList 文件名前缀，例如 `JobList` 对应 `JobList.csv`。
- `filenames.ignoreRules`：默认 ignore 规则文件名。

不支持未知 YAML 字段、未知参数或多个 YAML 文档。

## 4. JobList

文件：`input\tables\JobList.csv`

```csv
ID,TYPE,SOURCE,DESTINATION,IGNORE,OVERFLOW_SIZE_MB,OVERFLOW_DESTINATION
1,backup,C:\source,C:\backup,rules.gitignore,1024,C:\overflow
2,compare,C:\source,C:\release,rules.gitignore,,
```

### 字段说明

- `ID`：任务标识。不能为空，且不能重复，大小写不敏感。
- `TYPE`：`backup` 或 `compare`。空值为兼容旧表格会按 `backup` 处理；其他未知值会报错。
- `SOURCE`：源目录。可使用相对于 `-input-dir` 的路径，目录必须存在。
- `DESTINATION`：
  - `compare` 必须填写绝对路径。
  - `backup` 可填写绝对路径。
  - backup 留空且未显式设置 `-output-dir` 时，使用 `<input-dir 的父目录>\output\mirrors\<安全化 ID>`；使用默认 `<appRoot>\input` 布局时，等价于 `<appRoot>\output\mirrors\<安全化 ID>`。
  - backup 留空且显式设置 `-output-dir` 时，使用 `<output-dir>\mirrors\<安全化 ID>`。不会直接使用日志目录作为镜像。
- `IGNORE`：可选的 ignore 规则文件名或相对路径。未填写时使用 `filenames.ignoreRules`。
- `OVERFLOW_SIZE_MB`：大文件阈值，必须为非负整数。
- `OVERFLOW_DESTINATION`：overflow 文件目标目录，必须是绝对路径。

当 `OVERFLOW_SIZE_MB` 大于 0 时，backup 必须提供 `OVERFLOW_DESTINATION`。源文件大于阈值时：

- 主报告不把它列入普通 `added`、`modified`、`removed` 区块。
- 文件按源目录结构保存到 overflow 目标。
- 同路径 overflow 文件已存在时保留现有文件，并记录 `skipped-overflow-existing`。
- 如果目标镜像原先有同名文件，会先归档并删除该目标文件。

路径之间不允许重叠。例如，`DESTINATION` 不能位于 `SOURCE` 内，`OVERFLOW_DESTINATION` 也不能位于 `SOURCE`、`DESTINATION` 或日志目录内。

`SOURCE`、`DESTINATION` 和 `OVERFLOW_DESTINATION` 的路径本身及已存在的父目录不能包含 Symbolic Link 或 Windows Junction。存在链接时请改用真实目录路径；这样可避免根链接被文件遍历 API 扫描为空而误判目标文件已删除。

## 5. Ignore 规则

Ignore 规则使用 gitignore 风格。例如：

```text
*.tmp
.git/
node_modules/
```

被 ignore 的源文件不会复制。若目标目录已经有同路径文件，该文件会被保留，不会被当作“源端删除”的文件清理。CSV 中会记录 `ignored` 或 `ignored-dir`。

## 6. 命令行

```powershell
go run . `
  -run 1 `
  -name daily `
  -input-dir C:\path\to\input `
  -output-dir C:\path\to\logs
```

- `-run`：按 `ID` 选择一个任务；留空时按 CSV 顺序运行全部任务。
- `-name`：为本次归档命名。允许字母、数字、`-` 和 `_`；不允许路径字符、`.`、`..` 和 Windows 保留名称。
- `-input-dir`：输入根目录。
- `-output-dir`：可选的集中输出目录。显式传入后，所有日志写到其中；未传入时日志默认跟随 destination。

相对目录参数以 appMirror 根目录为基准，不依赖启动时的当前工作目录。默认布局为：

```text
<appRoot>\input\   只读配置和表格
<appRoot>\output\  空 DESTINATION 时的默认镜像根目录
```

`-output-dir` 只在 CLI 显式设置时启用集中日志；同时空 `DESTINATION` 的 backup mirror 会使用该目录下的 `mirrors\<安全化 ID>`。

未显式传入 `-output-dir` 时，日志位于 destination 的同级目录。例如：

```text
C:\backups\application\
C:\backups\application.appMirror.log\
```

日志不在 destination 内，因此不会被后续扫描当作镜像文件。若需要把多个任务日志集中管理，可显式提供 `-output-dir`，此时日志布局恢复为 `<output-dir>\<source目录名>.log\`。

集中日志模式下，不同 Job 的 source 目录名相同会映射到同一个 log 根目录，预检会直接拒绝该组任务；可改用不同 source 目录名或 destination 同级日志模式。

重复使用已有 `-name` 会失败，不会覆盖旧归档。未指定 `-name` 时使用运行 ID。

## 7. compare 行为

compare 的“只读”指 source 和 destination 中的业务文件；它仍会创建日志目录、累计日志和单次报告快照。compare 执行以下操作：

1. 扫描源目录和目标目录。
2. 计算 added、modified、removed。
3. 写入 Markdown 和 CSV。
4. 不复制、不修改、不删除 source 或 destination 中的业务文件。

即使 `initial_detail: false`，报告仍包含每个变化文件的路径：

```text
### Added
- `new-file.txt`
```

`initial_detail: true` 时还会输出允许大小内的 inline diff。二进制文件不会输出文本 diff。

## 8. backup 行为

backup 按相对路径镜像文件：

- source 中新增：复制到 destination，并保存 added 归档。
- 内容修改：先保存旧版和新版，然后替换 destination。
- destination 中多余：先保存 deleted 归档，再删除目标文件。
- 内容相同：不修改。

被 ignore、overflow、无法读取或不支持的特殊文件不会被当作普通 mirror 变化处理。无法读取或不支持的特殊路径会在控制台显示警告并从对应 diff 路径中保护排除，但当前不会作为独立状态写入 Markdown 或 CSV。

source 中的普通空目录和非 ignore 目录会同步创建到 destination。目标端已经多余的空目录不会被自动删除。

复制使用临时文件和替换回退机制；如果扫描后源文件内容发生变化，本次复制会失败并保留目标旧文件。

## 9. 输出目录

未指定 `-output-dir` 时，日志根目录为 destination 的同级目录：

```text
<destination>.appMirror.log\
```

每次任务保存独立归档：

```text
<destination>.appMirror.log\
  log_detailed.md
  log_brief.csv
  <运行ID或name>\
    log_detailed.md
    log_brief.csv
    added\
    deleted\
    modified\
      original\
      new\
```

- `added`：新增文件内容。
- `deleted`：删除前的目标文件。
- `modified\original`：修改前内容。
- `modified\new`：修改后内容。
- compare 任务不创建业务文件归档，目录中只保存报告和 CSV 快照。

日志根目录的 Markdown 和 CSV 是累计记录；运行目录中的文件是单次快照。

## 10. CSV 状态

`log_brief.csv` 的表头为：

```text
run_id,src,dst,status
```

常见状态包括：

- `added`
- `modified`
- `removed`
- `removed-over-limit`
- `added-overflow`
- `skipped-overflow-existing`
- `ignored`
- `ignored-dir`
- `failed`（同步已执行部分发生错误时，追加失败标记）

完全未变化的文件不写入 CSV。

`max_diff_mb` 是单个文件的 inline diff 上限，不是单次报告总大小上限。大量文件同时变化时，详细报告仍可能较大。

## 11. 错误与并发

程序会在执行 `-run` 选中的任务前预检 JobList 中的全部 job，包括不同任务之间的路径重叠。任一 job 路径、类型、ID 或配置错误，都会阻止本次任务开始。

每次运行同时锁定日志目录以及 source、destination、overflow 的规范路径。默认日志锁位于 `<destination>.appMirror.log\.appMirror.lock`；显式 `-output-dir` 时为对应集中日志目录中的 `.appMirror.lock`。跨目录锁保存在当前用户缓存的 `appMirror\locks` 中。如果提示锁文件已存在，请先确认没有 appMirror 仍在运行。只有确认进程已经停止后，才能删除提示的锁文件。
