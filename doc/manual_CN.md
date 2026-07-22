# appMirror 使用手册

`appMirror` 会根据 `input/tables/JobList.csv` 对源目录进行备份或对比。

## 文件

- `input/runsettings/runsettings.yaml`
- `input/tables/JobList.csv`
- `input/tables/rules.gitignore`

## 运行配置

`input/runsettings/runsettings.yaml`

- `parameters.max_diff_mb`：单文件内联 diff 的最大 MB
- `parameters.initial_detail`：首次详细报告是否输出完整文件 diff
- `filenames.jobList`：job 列表 CSV 的文件名前缀
- `filenames.ignoreRules`：忽略规则文件名前缀

## Job 列表

`JobList.csv` 的列：

- `ID`
- `TYPE`
- `SOURCE`
- `DESTINATION`
- `IGNORE`
- `OVERFLOW_SIZE_MB`
- `OVERFLOW_DESTINATION`

`SOURCE` 可以相对 `input-dir`。`DESTINATION` 和 `OVERFLOW_DESTINATION` 必须是绝对路径，并且 `OVERFLOW_DESTINATION` 不能位于 `DESTINATION` 里面。`OVERFLOW_SIZE_MB` 和 `OVERFLOW_DESTINATION` 控制 overflow 处理；overflow 文件会按源目录结构保存在该目录下，已有同一路径文件会跳过，并且不会出现在主报告的 `added` / `modified` / `removed` 区块里。

`TYPE` 取值：

- `backup`
- `compare`

## CLI

```bash
go run . -run 1 -name testing -input-dir C:\path\to\inputs -output-dir C:\path\to\output
```

- `-run`：按 `ID` 选择 job；留空时按 CSV 顺序运行全部 job。任务按顺序串行执行，遇到错误会中止后续任务。
- `-name`：给本次运行的归档目录命名
- `-input-dir`：输入根目录
- `-output-dir`：日志输出根目录

## 行为

### backup

- 比较 `SOURCE` 和 `DESTINATION`
- 新文件复制到目标
- 修改文件更新目标
- 缺失文件从目标删除
- 每次运行的归档放在 `output-dir\<source>.log\<run_id 或 name>\`

如果 `DESTINATION` 为空，backup 会使用 `output-dir` 作为目标基准；如果填写，则必须是绝对路径。

### compare

- 比较 `SOURCE` 和 `DESTINATION`
- 不复制、不删除文件
- 只输出同样风格的差异报告和 brief 日志快照

`compare` 时 `DESTINATION` 必填，且必须是绝对路径。

## 输出

在 `output-dir\<source>.log\<run_id 或 name>\` 下：

- `log_detailed.md`
- `log_brief.csv`
- `added\`
- `modified\`
- `deleted\`

## 说明

- `added` 和 `modified` 保留源文件夹结构。
- `deleted` 也保留源文件夹结构。
- `modified` 中原文件保持原名，新文件命名为 `name_modified.ext`。
- overflow 只在 `backup` job 中处理，并且不会出现在主报告的 `added` / `modified` / `removed` 区块里。
