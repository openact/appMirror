# appMirror 技术文档

## 1. 技术目标

`appMirror` 当前采用以下约束：

1. 配置错误必须在第一个 job 执行前暴露。
2. 危险路径和危险名称必须被拒绝，不能依赖运行时删除后的结果自证。
3. compare 只读；summary 报告仍保留完整变化路径。
4. backup 对每个文件使用临时文件、校验和回退替换。
5. 每次运行都有独立归档；已有命名归档不会被覆盖。
6. 日志目录通过互斥锁避免并发追加冲突。

## 2. 代码结构

- `main.go`：将相对 CLI 路径锚定到 appMirror 根目录、解析公共路径，并调用 `backupchangelog.Run`。
- `internal\app.go`：全局预检、job 验证、运行调度、报告落盘。
- `internal\config.go`：严格 YAML/CSV 解析和参数验证。
- `internal\files.go`：扫描、ignore、diff 输入生成、同步、归档和复制。
- `internal\report.go`：Markdown diff 与汇总报告。
- `internal\types.go`：配置、文件快照和变化记录。
- `internal\*_test.go`：回归测试。

## 3. 执行流程

### 3.1 全局预检

`Run` 依次执行：

1. `loadRunSettings`
2. `validateRunSettings`
3. `loadBackupJobRows`
4. 对 JobList 中全部行调用 `validateJob`
5. 检查不同 job 是否映射到同一 log 根目录
6. `validateInterJobIsolation` 检查所有配置任务之间的交叉重叠
7. 根据 `-run` 选择实际执行集合
8. 检查显式 archive label 是否已存在
9. 逐个调用 `runValidatedJob`

因此 JobList 中第二个 job 的配置错误不会使 `-run 1` 的第一个 job 部分执行。两个任务共用 source 只读时允许继续，但 source 与另一个 job 的 destination/overflow/log 重叠会被拒绝。

### 3.2 Job 验证

`validateJob` 返回 `validatedJob`，其中保存已解析的绝对路径、job 类型、log 根目录和 ignore 规则位置。

验证项包括：

- `ID` 非空。
- `TYPE` 只能是 `backup` 或 `compare`；空值会为兼容旧表格归一化为 `backup`。
- source 存在且为目录。
- destination 绝对路径；compare 必填。
- backup 的空 destination 在未显式设置 `-output-dir` 时映射到 `<input-dir 的父目录>\output\mirrors\<安全 job ID>`；使用默认 `<appRoot>\input` 时为 `<appRoot>\output\mirrors\<安全 job ID>`。显式设置 `-output-dir` 时映射到 `<output-dir>\mirrors\<安全 job ID>`。
- overflow 阈值非负；启用阈值时必须提供 overflow 目标。
- ignore 文件存在且为普通文件。
- source、destination、overflow 和 log 根目录两两不重叠。
- source、destination、overflow 的根路径及已存在父组件不得包含 Symbolic Link/Junction。

路径比较使用绝对路径、Windows 大小写无关比较以及可解析范围内的 Symlink/Junction 归一化。

根链接采用拒绝策略，而不是自动解析为真实目录。`os.Stat` 可跟随目录链接，但 `filepath.WalkDir` 的根链接语义不等同于真实目录；拒绝根链接可避免 source 或 destination 被误扫描为空并触发破坏性 mirror 操作。

### 3.3 Archive 名称

`validateArchiveLabel` 仅允许字母、数字、`-`、`_`。它拒绝：

- `.`、`..`。
- 路径分隔符和其他字符。
- `CON`、`PRN`、`AUX`、`NUL`、`COM1`–`COM9`、`LPT1`–`LPT9`。

已有显式名称归档不能覆盖。`runValidatedJob` 使用 `os.Mkdir` 进行独占创建。

## 4. 扫描语义

### 4.1 source

`scanSource` 递归扫描普通文件，记录：

- 相对路径。
- SHA-256。
- 大小。
- 权限。
- 修改时间。
- 文本/二进制分类。

source 树只遍历一次。扫描同时收集 ignored actions 和需要在 backup 中建立的目录。文件通过固定缓冲区流式计算 SHA-256，不在 `fileRecord` 中保留完整内容。

遇到 symlink、特殊文件或读取失败时，记录 skipped 路径并从本次镜像变化集合中排除对应目标及其子树，避免误删不可确认内容。

### 4.2 destination

`scanCurrent` 只收集普通文件。符号链接和特殊文件同样进入 skipped 集合。目录本身不参与文件 diff。

### 4.3 ignore

`scanSource` 在同一次遍历中记录 ignore 命中。`filterIgnoredFiles` 会从 destination diff 集合中删除：

- ignore 的精确文件路径。
- ignore 目录及其所有子路径。

因此 ignore 文件不会因为 source 扫描结果缺少该路径而被 backup 删除。

## 5. Diff 与报告

`diffTrees` 以相对路径合并 source 和 destination：

- 仅 source 存在：`added`
- 仅 destination 存在：`removed`
- 两边 SHA-256 不同：`modified`

compare 直接使用完整 diff。

backup 启用 overflow 阈值时，报告集合会同时排除超限 source 路径及其 destination 对应路径，使该文件只出现在 overflow 操作日志中。

`buildReport` 支持两种详细度：

- `fullDetail=true`：路径、类型、大小和小文件 inline diff。
- `fullDetail=false`：完整路径清单和统计，不生成 inline diff。

因此 `initial_detail: false` 不会隐藏新增、修改或删除文件名。

## 6. Backup 同步

`syncCurrentWithPolicy` 按排序后的相对路径执行：

1. 超限文件：
   - 目标同名文件存在时归档并删除。
   - overflow 同路径文件不存在时复制。
   - overflow 同路径文件已存在时记录 skipped。
2. 内容相同：记录 unchanged，但 CSV 不写 unchanged。
3. 修改文件：
   - 复制旧版到 `modified\original\<rel>`。
   - 复制新版到 `modified\new\<rel>`。
   - 替换 destination。
4. 新增文件：
   - 复制到 `added\<rel>`。
   - 复制到 destination。
5. 源端不存在的目标文件：
   - 复制到 `deleted\<rel>`。
   - 删除目标文件。

归档使用 original/new 两棵树，避免 `a.txt` 与 `a_modified.txt` 的命名冲突。

## 7. 文件替换与并发保护

### 7.1 单文件替换

`copyRecord` 的步骤：

1. 打开扫描时记录的原路径。
2. 在目标目录创建临时文件。
3. 流式写入临时文件，同时计算 SHA-256；写完后与扫描快照比较，不一致则中止。
4. `Sync` 并应用权限。
5. 若旧目标存在，将旧目标 rename 到回退文件。
6. 将临时文件 rename 到最终路径。
7. 设置修改时间。
8. 删除回退文件。

步骤 5–7 出错时尝试把旧文件恢复。该机制防止普通写入过程截断已有文件，但不是跨多文件的数据库式事务；进程在任意文件之间被终止时，已完成文件不会自动回滚。

### 7.2 扫描后修改检测

每个 `fileRecord` 保存原始路径和扫描时 SHA-256。复制过程边读取边计算哈希；扫描后修改会产生错误，而不是继续复制不一致快照，也不会额外完整读取文件。

### 7.3 多进程锁

`acquireJobLocks` 同时执行两级锁：

1. 在 log 根目录独占创建 `.appMirror.lock`。
2. 在当前用户缓存的 `appMirror\locks` 中，按 source、destination、overflow 规范路径的 SHA-256 独占创建全局路径锁。

不同输出目录运行的两个进程也不能并发修改同一个 destination。多个锁按照排序后的路径顺序获取，避免交叉锁死。正常退出、错误返回和 panic 通过 defer 尝试删除锁；进程被强制终止时可能留下锁文件，需人工确认无进程后删除。

## 8. 配置验证

YAML decoder 启用 `KnownFields(true)`，并禁止多个 YAML 文档。

额外验证包括：

- `max_diff_mb` 必须是大于 0 的整数。
- `initial_detail` 必须是 boolean 或可解析 boolean 字符串。
- parameter 键加载时转换为小写；大小写不同但归一化后重复的键会报错。
- 参数、filename 和 file-location map 仅允许已定义键。
- CSV 表头不能重复。
- CSV 必须包含 `ID`、`SOURCE`、`DESTINATION`。
- Job ID 不能为空或重复。
- overflow 大小必须非负。

## 9. 日志一致性

`runValidatedJob` 先计算 diff，再执行 backup。业务同步成功后写入：

- log 根累计 `log_detailed.md`
- log 根累计 `log_brief.csv`
- 单次归档 `log_detailed.md`
- 单次归档 `log_brief.csv`

compare 的 `backupActions` 直接由变化记录生成，不调用同步函数；只读保证针对 source/destination 业务文件，不包含日志和报告目录本身。

CSV 不记录 `unchanged`，其余状态均保留，以便忽略文件、overflow、目标删除和部分失败能够审计。同步中途失败时，已完成 action 会落入失败日志，并追加 `failed` 状态。无法读取或不支持的特殊路径当前只输出控制台警告并排除对应 diff，不作为独立 CSV/Markdown 状态记录。

## 10. CLI 路径布局

`main.go` 中的 `appMirrorRoot` 在生产环境使用可执行文件所在目录；在 `go run`/临时编译环境中使用工作目录，若当前目录名为 `input` 则自动回到其父目录。main.go 仅在 CLI 显式设置 `-output-dir` 时把输出路径传入内部运行器，否则内部运行器采用 destination 同级日志布局。

默认参数解析后的布局为：

```text
<appRoot>\input
<appRoot>\output
```

显式传入绝对 `-input-dir` 或 `-output-dir` 时保留用户路径。显式传入相对路径时相对于 appRoot。appMirror 只注册并解析 `-input-dir`、`-output-dir`，不调用会隐式创建 `output\.work` 的公共 `Resolve()`。

`-output-dir` 只有在 CLI 显式设置时启用集中日志；同时会作为空 `DESTINATION` 的 mirror 根目录。未设置时，空 destination 以 input 父目录下的 `output\mirrors` 为准。

日志布局分两种：

- 默认：`<destination>.appMirror.log`
- 显式 `-output-dir`：`<output-dir>\<source目录名>.log`

日志始终位于 destination 外部，不进入镜像 diff。日志、归档和 CSV 属于持久输出，不放入 `.work`。

集中日志模式只使用 source 最后一段目录名作为 log 目录名。不同 job 的 source 目录名相同、但路径不同时，会在预检阶段被判为 log 根目录冲突。

## 11. 测试

运行：

```powershell
go test ./...
go vet ./...
```

测试覆盖：

- 危险 archive label。
- 路径重叠。
- compare 只读与 summary 逐路径输出。
- ignore 目标文件保留。
- 多 job 全量预检。
- 空 destination 使用独立 mirror。
- overflow 配置约束。
- modified 归档命名冲突。
- 扫描后源文件变化。
- 单文件原子替换。
- CSV/YAML 严格验证。
- 并发 run lock。
- 从 `input` 工作目录解析默认路径时仍回到 appRoot。
- 流式扫描/复制在源文件扫描后变化时拒绝写入。
- 参数键大小写不敏感。
- CLI 路径解析不隐式创建 output 或 `.work`。
- 测试锁写入隔离目录。

## 12. 当前边界

- 当前版本不提供跨文件事务或崩溃后的自动 resume。
- 文件扫描和复制为流式处理；inline diff 仅按 `max_diff_mb` 范围读取单个文件。
- source 中的非 ignore 目录（包括空目录）会创建到 destination；目录不参与文件 diff，目标端多余空目录不会删除。
- Symlink/Junction 和其他特殊文件被保护和跳过，不复制。
- 配置为根目录或其父组件的 Symbolic Link/Junction 会直接报错。
- 文件权限和时间用于复制保真，但仅内容 SHA-256 决定 added/modified/removed。
- `max_diff_mb` 是逐文件 inline diff 上限，不是单次报告总大小预算。
