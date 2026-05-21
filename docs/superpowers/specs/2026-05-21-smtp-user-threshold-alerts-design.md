# SMTP User Threshold Alerts Design

Date: 2026-05-21

## Summary

This document defines a user-facing SMTP alert feature for `sub2api-punishment`.
When a user accumulates configured successful punishment counts within the current
retention window, the sidecar sends an email warning to the user's primary
Sub2API email address.

The feature keeps Sub2API as the source of truth for users and penalties:

- punishment detection and deductions continue to use Sub2API Admin APIs
- user email lookup uses the existing Sub2API Admin user detail API
- email delivery uses SMTP because Sub2API does not expose a public generic
  send-email API
- alert state is stored locally in SQLite for de-duplication and audit

## Goals

- Send an email to the punished user when successful punishment count reaches a
  configured threshold level.
- Support multiple configurable threshold levels, such as `3,5,10`.
- Count only local audit records whose status is `penalized`.
- Keep the counting window aligned with `RETENTION_WINDOW`.
- Use the user's primary email from `GET /api/v1/admin/users/:id`.
- Avoid duplicate emails for the same user and threshold.
- Treat alert delivery as a side effect that must not break punishment success.
- Keep configuration in environment variables, consistent with the existing
  service.

## Non-Goals

- No generic email API added to Sub2API.
- No direct reads from the Sub2API database.
- No local `user_id -> email` mapping.
- No per-threshold custom templates in the first version.
- No banning, API key revocation, or other user status changes.
- No asynchronous job worker in the first version.

## Confirmed Sub2API API Dependencies

Sub2API exposes an Admin user detail endpoint:

```text
GET /api/v1/admin/users/:id
```

The response includes the user's primary `email` field. The sidecar should add a
client method that calls this endpoint after admin authentication has already
been established.

If the endpoint returns no usable email, the alert is skipped and recorded
locally. The sidecar must not invent or infer an email address from other data.

## Architecture

Add a small notifier component that is called after a successful punishment:

1. `Runner` successfully calls `SubtractBalance`.
2. `Runner` marks the audit record as `penalized`.
3. `Runner` calls `Notifier.AfterPenalized`.
4. The notifier counts the user's current `penalized` records in SQLite.
5. The notifier determines the highest newly reached threshold.
6. The notifier checks local alert state for `(user_id, threshold)`.
7. The notifier fetches the user email from Sub2API.
8. The notifier renders the unified template and sends it through SMTP.
9. The notifier records the final alert status.

The notifier should be optional. If SMTP alerts are disabled or no thresholds are
configured, the runner should skip the notification step entirely.

## Configuration

Add environment variables to `internal/config`.

```text
SMTP_ENABLED=false
SMTP_HOST=
SMTP_PORT=587
SMTP_USERNAME=
SMTP_PASSWORD=
SMTP_FROM_EMAIL=
SMTP_FROM_NAME=Sub2API Punishment
SMTP_USE_TLS=true
ALERT_THRESHOLD_LEVELS=3,5,10
ALERT_EMAIL_SUBJECT=[{{from_name}}] 账户处罚提醒
ALERT_EMAIL_TEMPLATE=
```

Validation rules:

- If `SMTP_ENABLED=false`, SMTP fields are optional.
- If `SMTP_ENABLED=true`, require:
  - `SMTP_HOST`
  - `SMTP_PORT > 0`
  - `SMTP_FROM_EMAIL`
  - at least one positive threshold in `ALERT_THRESHOLD_LEVELS`
- `SMTP_USERNAME` and `SMTP_PASSWORD` are optional because some deployments may
  use trusted relay hosts.
- Thresholds are parsed as sorted unique positive integers.
- Invalid threshold values fail configuration loading instead of being silently
  ignored.

The default email body should be built into the code so operators do not need to
set `ALERT_EMAIL_TEMPLATE` for the feature to work. The default subject and body
are:

```text
[{{from_name}}] 账户处罚提醒
您好，

这是 {{from_name}} 的自动提醒。

处罚原因：生成图片违规
您的账户在最近 {{window}} 内已累计成功处罚 {{penalty_count}} 次，达到提醒阈值 {{threshold}} 次。

用户ID：{{user_id}}

如后续继续触发处罚，系统可能发送进一步提醒。
此邮件由系统自动发送，请勿直接回复。
```

Supported subject and body template placeholders:

- `{{from_name}}`
- `{{user_id}}`
- `{{penalty_count}}`
- `{{threshold}}`
- `{{penalty_amount}}`
- `{{currency}}`
- `{{window}}`

## Local Alert Store

Add a new SQLite table:

```sql
CREATE TABLE IF NOT EXISTS alert_records (
  user_id INTEGER NOT NULL,
  threshold INTEGER NOT NULL,
  penalty_count INTEGER NOT NULL DEFAULT 0,
  email TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  last_error TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (user_id, threshold)
);
```

Alert statuses:

- `pending`
- `sent`
- `skipped_missing_email`
- `failed_retryable`
- `failed_permanent`

The existing retention prune step should also prune `alert_records` by
`updated_at`, using the same cutoff derived from `RETENTION_WINDOW`.

## Counting and Threshold Semantics

The alert count is based only on local audit records with:

```text
status = penalized
```

The count naturally follows the retention window because old audit rows are
pruned by the existing retention mechanism.

For threshold levels `3,5,10`:

- the 3rd successful punishment sends the threshold 3 alert
- the 4th successful punishment sends nothing
- the 5th successful punishment sends the threshold 5 alert
- the 6th through 9th successful punishments send nothing
- the 10th successful punishment sends the threshold 10 alert

If multiple thresholds are newly eligible, send only the highest eligible
unsent threshold for that processing event. This prevents replay or historical
backfill from sending several old-stage emails at once.

Example:

- thresholds: `3,5,10`
- user already has 5 `penalized` records
- no alert records exist because SMTP was enabled later
- next successful punishment brings the count to 6
- send only threshold 5, not threshold 3 and 5

## De-Duplication

Use `(user_id, threshold)` as the alert identity.

Rules:

- If status is `sent`, never send that threshold again while the alert record is
  retained.
- If status is `skipped_missing_email`, allow retry on later eligible events
  because the user's email may be added later.
- If status is `failed_retryable`, allow retry on later eligible events.
- If status is `failed_permanent`, do not retry automatically.

When `alert_records` is pruned by retention, the same user can receive the same
threshold again in a future retention window.

## Missing Email Behavior

When the threshold is reached, the notifier calls:

```text
GET /api/v1/admin/users/:id
```

If the call succeeds but `email` is empty:

- write or update the alert record as `skipped_missing_email`
- log `event=alert_skipped_missing_email`
- do not return an error to the punishment flow

If the user detail call fails:

- classify transient transport and 5xx errors as `failed_retryable`
- classify 4xx user lookup failures as `failed_permanent`
- log `event=alert_failed`
- do not return an error to the punishment flow

## SMTP Behavior

The SMTP sender should support:

- TLS-enabled submission, normally port 587
- optional authentication
- HTML body support if the template includes HTML
- context-aware timeout through the existing HTTP timeout or a dedicated SMTP
  timeout derived from it

The sender should keep error classification conservative:

- network timeout, temporary SMTP 4xx, connection refused:
  `failed_retryable`
- authentication failure, invalid sender, invalid recipient, malformed template:
  `failed_permanent`

## Email Content

Use one template for all thresholds.

The default subject:

```text
[{{from_name}}] 账户处罚提醒
```

The default body should explain:

- the sender name from `SMTP_FROM_NAME`
- the fixed punishment reason `生成图片违规`
- the current counted punishment total within the retention window
- the threshold that triggered the alert
- further violations may lead to additional penalties according to operator
  policy

The message should not expose raw upstream error payloads or sensitive system
details.

## Logging

Add structured log lines through the existing runner log writer:

```text
event=alert_sent user_id=... threshold=... penalty_count=... email=...
event=alert_skipped_missing_email user_id=... threshold=...
event=alert_failed user_id=... threshold=... status=... error="..."
```

## Testing Strategy

Add regression tests for:

- environment parsing and validation of SMTP config
- threshold parsing, sorting, and de-duplication
- counting only `status=penalized`
- alert record de-duplication by `(user_id, threshold)`
- missing user email skips without failing `RunOnce`
- SMTP failure records `failed_retryable` or `failed_permanent`
- successful SMTP send records `sent`
- replay or duplicate scans do not re-send already sent thresholds
- retention pruning removes old alert records with old audit records

Existing tests should continue to pass with SMTP disabled by default.

## Rollout

1. Deploy with `SMTP_ENABLED=false`.
2. Configure SMTP variables and threshold levels.
3. Run `go run ./cmd/sub2api-punishment once` in a staging or dry-run
   environment with test SMTP credentials.
4. Enable `SMTP_ENABLED=true`.
5. Monitor `event=alert_*` logs and `alert_records`.

## Decisions

All major behavior decisions are closed for the first implementation:

- recipient: punished user
- email source: existing Sub2API Admin user detail API
- threshold style: configurable layered thresholds
- config source: environment variables
- template style: one unified template
- count window: follows `RETENTION_WINDOW`
- counting status: only `penalized`
