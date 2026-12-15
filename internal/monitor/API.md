# 主机监控 API

这些接口由面板统一鉴权，时间均为 Unix 秒，百分比的范围是 0 到 100。容量按字节、速率按每秒字节数返回。只有 Linux 启动采集器。其他系统的 `supported` 为 `false`，可用于检查接口和页面空状态。

| 方法与路径 | 内容 |
| --- | --- |
| `GET /api/monitor/now` | 最近一次采样、进程排行、流量账期和最近 20 条 OOM 记录 |
| `GET /api/monitor/history?from=…&to=…&limit=360` | 返回 `step` 和按时间升序排列的 `points`。默认最近 7 天，点数上限可设为 2 到 1500 |
| `GET /api/monitor/top?at=…` | 返回最接近指定时间的进程快照，距离超过当前常规快照间隔时返回 `null` |
| `GET /api/monitor/settings` | 当前采集和流量设置 |
| `POST /api/monitor/settings` | 提交 JSON，支持部分更新，成功后返回完整设置 |

## 指标

- 主机字段包括 `host`、`os`、`kernel`、`cores`、`uptime`（秒）和 `interfaces`。
- `current` 包含 `ts`、1/5/15 分钟平均负载 `load/load5/load15`、`cpu`、`memory`、根分区占用率 `disk`、下载/上传 `rx/tx` 和磁盘读写 `read/write`。磁盘速率来自整盘计数，跳过分区、回环设备和常见叠加设备。首次采样没有前后差值，速率和 CPU 为 0。
- `mem` 包含 `total/available/cached/swapTotal/swapUsed`。占用率以 MemAvailable 为依据，缓存为 Cached 加 SReclaimable 减 Shmem。`storage` 提供根分区 `total/used`。
- `psi.cpu/memory/io` 读取 Linux PSI 中 some 的 10 秒平均百分比。不可用时对应值为 `null`。`oom` 中的 `{ts,count}` 是本次检测到的 `oom_kill` 增量。
- `top` 和历史快照有 `ts/reason` 及三组排行 `cpu/memory/io`。每组至多 5 个活跃进程，记录 `pid/name/cpu/rss/read/write`。CPU 按整机总算力归一化，IO 按读写之和排序。仅读取名称，不保存命令行。读不到 IO 计数或进程在两次采样之间已经退出时，对应排行可能不完整。
- `traffic` 中的 `today/yesterday/month` 分别包含 `rx/tx`。当前账期是服务器本地时间 `[start,end)`，短月的重置日自动截到月底。`forecast` 按已过时长线性估算整期双向流量，`quota` 为双向总额度，达到额度时 `alert` 为真。只累计监控开始后可观测到的流量，重启面板时通过相同系统启动 ID 的网卡计数器补差，补差计入恢复当天。切换网卡只影响之后的采样。

## 历史与回溯

历史接口默认返回 JSON。追加 `format=zip`（例如 `GET /api/monitor/history?format=zip`）可获取 `application/zip` 格式的 `history.zip`，其中仅包含同一份数据 `history.json`。错误响应始终使用 JSON。

每 5 秒采样一次，内存环形缓冲区保留最近 720 次采样。每分钟在一次 SQLite 事务内写入分钟峰值并更新 15 分钟、3 小时两级汇总。退出时补写当前分钟。历史图按返回的 `step` 合并窗口，每个点的指标分别取窗口内最大值，停机空档不补零。细粒度历史在重启后或超出缓冲区时以分钟峰值显示。

点击曲线时，用点的 `cpuAt`、`memoryAt` 或 `ioAt` 查询对应峰值时刻的进程，`ioAt` 取读写之和最大时的时间。每分钟分别保留达到阈值的 CPU、内存和 IO 峰值快照，相同时刻合并。快照的 `reason` 是 `live`、`periodic` 或逗号分隔的 `cpu,memory,io`。普通采样点可能只有附近的低频快照，展示时应标明返回的实际时间。

## 设置

| 键 | 默认值 | 范围 |
| --- | --- | --- |
| `retentionDays` | 14 | 历史、进程快照和 OOM 按天保留，0 为一直保留，流量日汇总独立保留 62 天 |
| `snapshotMinutes` | 15 | 常规快照间隔分钟数，0 为关闭 |
| `cpuThreshold` | 85 | 0 到 100，单位为百分比，0 为关闭 |
| `memoryThreshold` | 90 | 0 到 100，单位为百分比，0 为关闭 |
| `ioThreshold` | 20 | 整机读写之和，单位为 MiB/s，0 为关闭 |
| `resetDay` | 1 | 每月第 1 到 31 天 |
| `quotaGiB` | 0 | 以 GiB 为单位，可用小数，0 为不限 |
| `interface` | 空字符串 | 指定 `interfaces` 中的一张网卡。留空时合计流量，按名称跳过 lo、Docker、veth 及常见隧道和虚拟网桥 |
