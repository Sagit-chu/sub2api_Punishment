# sub2api-punishment

一个独立的守护进程，用来扫描 Sub2API 中明确的图片政策违规记录，并对命中的用户执行固定金额扣款。所有处理结果都会写入本地 SQLite，便于审计、重放和排查失败记录。

## 方案目标

- 只处理明确的违规事件，不做内容生成或人工复核替代。
- 使用固定金额扣款，避免按事件复杂计费。
- 支持守护进程持续扫描，也支持单次执行和回放补偿。
- 所有扣款和失败记录都可追踪、可查询、可保留。
- 默认以只记录不扣款的方式做验证，再切换到真实扣款。

## 设计思路

- 使用管理员账号和密码登录 Sub2API，不依赖 API 密钥。
- 守护进程按固定间隔轮询，默认每 `5s` 扫描一次。
- 查询时带回溯窗口，默认查看最近 `2m` 的事件，避免漏掉刚写入的数据。
- 命中规则只看明确的违规码，默认包含 `content_policy_violation` 和 `auto_suspected_policy_violation`。
- 扣款结果、失败原因和重试状态统一落库到 SQLite，默认保留 `7d`，每次运行前会自动清理过期记录。
- 可选的 SMTP 提醒会在用户成功扣款累计达到配置阈值时发送到该用户的 Sub2API 主邮箱。
- 告警计数只统计本地 SQLite 中 `status=penalized` 的记录，窗口跟随 `RETENTION_WINDOW`。
- `DRY_RUN=true` 时只记录不扣款，适合上线前验证；`DRY_RUN=false` 时执行真实扣款。

## 主要命令

- `go run ./cmd/sub2api-punishment once`：单次扫描并处理。
- `go run ./cmd/sub2api-punishment daemon`：以守护进程方式持续运行。
- `go run ./cmd/sub2api-punishment replay 30`：回放最近 30 分钟的记录。
- `go run ./cmd/sub2api-punishment list-failed`：列出失败的扣款记录。

## 配置项

必填项：

- `SUB2API_BASE_URL`：Sub2API 地址
- `SUB2API_ADMIN_EMAIL`：管理员邮箱
- `SUB2API_ADMIN_PASSWORD`：管理员密码

常用项：

- `POLL_INTERVAL`：轮询间隔，默认 `5s`
- `LOOKBACK_WINDOW`：回溯窗口，默认 `2m`
- `RETENTION_WINDOW`：SQLite 日志保留时间，默认 `7d`
- `PENALTY_ENABLED`：是否启用扣款，默认 `true`
- `PENALTY_AMOUNT`：每次扣款金额，默认 `1.0`
- `PENALTY_CURRENCY`：币种，默认 `USD`
- `MATCH_CODES`：命中的违规码，默认 `content_policy_violation,auto_suspected_policy_violation`
- `SQLITE_PATH`：SQLite 路径，默认 `./data/punishment.db`
- `HTTP_TIMEOUT`：HTTP 超时，默认 `10s`
- `MAX_RETRIES`：最大重试次数，默认 `5`
- `RETRY_BACKOFF`：重试退避，默认 `2s`
- `RETRY_BACKOFF_MAX`：最大退避，默认 `60s`
- `LOG_LEVEL`：日志级别，默认 `info`
- `DRY_RUN`：是否只记录不扣款，默认 `false`
- `SMTP_ENABLED`：是否启用邮件提醒，默认 `false`
- `SMTP_HOST`：SMTP 主机
- `SMTP_PORT`：SMTP 端口，默认 `587`
- `SMTP_USERNAME`：SMTP 用户名，可选
- `SMTP_PASSWORD`：SMTP 密码，可选
- `SMTP_FROM_EMAIL`：发件邮箱
- `SMTP_FROM_NAME`：发件人名称，默认 `Sub2API Punishment`
- `SMTP_USE_TLS`：是否启用 TLS，默认 `true`；端口为 `465` 时自动使用隐式 TLS，其他常见提交端口走 `STARTTLS`
- `ALERT_THRESHOLD_LEVELS`：提醒阈值，逗号分隔，例如 `3,5,10`
- `ALERT_EMAIL_SUBJECT`：提醒邮件主题，默认 `[{{from_name}}] 账户处罚提醒`
- `ALERT_EMAIL_TEMPLATE`：提醒邮件正文模板，可选，留空使用内置中文模板，支持 `{{from_name}}`、`{{user_id}}`、`{{penalty_count}}`、`{{threshold}}`、`{{penalty_amount}}`、`{{currency}}`、`{{window}}`

示例：

```bash
SUB2API_BASE_URL=https://api.example.com
SUB2API_ADMIN_EMAIL=admin@example.com
SUB2API_ADMIN_PASSWORD=your-password
POLL_INTERVAL=5s
LOOKBACK_WINDOW=2m
RETENTION_WINDOW=7d
PENALTY_AMOUNT=0.3
DRY_RUN=false
SMTP_ENABLED=false
ALERT_THRESHOLD_LEVELS=3,5,10
```

## 部署方法

### 方式一：本地编译后部署到服务器

1. 执行测试并编译：

```bash
go test ./...
go build -o bin/sub2api-punishment ./cmd/sub2api-punishment
```

2. 在服务器上准备目录：

```bash
mkdir -p /opt/sub2api-punishment/bin
mkdir -p /opt/sub2api-punishment/data
```

3. 上传二进制到 `/opt/sub2api-punishment/bin/sub2api-punishment`。
4. 写入环境文件 `/opt/sub2api-punishment/sub2api-punishment.env`，内容至少包含前面的必填项。
5. 配置 systemd 服务，示例：

```ini
[Unit]
Description=Sub2API punishment sidecar
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=sub2api
Group=sub2api
WorkingDirectory=/opt/sub2api-punishment
Environment=GODEBUG=http2client=0
EnvironmentFile=/opt/sub2api-punishment/sub2api-punishment.env
ExecStart=/opt/sub2api-punishment/bin/sub2api-punishment daemon
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
```

6. 重新加载并启动服务：

```bash
systemctl daemon-reload
systemctl enable --now sub2api-punishment
```

### 方式二：直接在服务器上验证

如果只想先验证一次，可以运行：

```bash
/opt/sub2api-punishment/bin/sub2api-punishment once
```

## 日志与排查

- 查看服务状态：`systemctl status sub2api-punishment`
- 跟踪实时日志：`journalctl -u sub2api-punishment -f`
- 查看失败记录：`/opt/sub2api-punishment/bin/sub2api-punishment list-failed`

## 运行建议

- 上线前先用 `DRY_RUN=true` 跑一段时间，确认命中规则和 SQLite 记录正常。
- 确认日志里只出现预期的违规码后，再切换到 `DRY_RUN=false`。
- 生产环境建议将 `PENALTY_AMOUNT`、`MATCH_CODES` 和 `RETENTION_WINDOW` 固定下来，避免频繁调整。
- SMTP 提醒建议先保持 `SMTP_ENABLED=false` 做灰度验证，确认用户邮箱能正常从 Sub2API 读取后再打开。
- 告警不会影响扣款主流程，SMTP 失败只会记录本地 `alert_records`。

## 开源协议

MIT License，见 [LICENSE](LICENSE)。
