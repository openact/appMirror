# appMirror

`appMirror` 是一个 Go 命令行工具，用于按 JobList 对目录进行备份或只读对比，并输出可审计的 Markdown 和 CSV 记录。

## 运行前提

- Go 1.26.5 或兼容版本。
- `input\runsettings\runsettings.yaml` 和 `input\tables\JobList.csv` 已配置。

## 快速开始

1. 配置 `input\runsettings\runsettings.yaml`。
2. 配置 `input\tables\JobList.csv`。
3. 运行：

```powershell
go run . -run 1 -name daily -input-dir C:\path\to\input -output-dir C:\path\to\logs
```

`-run` 为空时按 CSV 顺序运行全部任务；任一任务失败时停止。相同 `-name` 不会覆盖已有归档。

相对路径以 appMirror 根目录为基准。默认输入为 `<appRoot>\input`。默认日志放在 destination 同级目录 `<destination>.appMirror.log`，便于从备份目标直接追踪；显式提供 `-output-dir` 时改为集中输出。`input` 目录始终视为只读。

## 文档

- [用户手册](doc/manual_CN.md)：运行前提、CSV/YAML 配置、compare/backup 使用和输出解读。
- [技术文档](doc/technical_CN.md)：架构、执行顺序、路径安全、同步语义、失败处理和测试说明。

## 两种模式

- `compare`：只比较，不复制、不删除业务文件。Markdown 保留全部变化路径；可选输出 inline diff。
- `backup`：同步普通文件到目标目录，并为新增、修改和删除保存本次运行归档。

## 安全边界

程序会在执行任何 job 前预检全部配置，拒绝未知 job 类型、危险归档名称、重叠路径、非法数字和不完整配置。目标日志目录使用运行锁，防止并发任务破坏追加日志。
