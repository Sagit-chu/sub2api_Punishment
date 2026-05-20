# Sub2API Image Policy Punishment Sidecar Design

Date: 2026-05-20

## Summary

This document defines a non-invasive external automation plugin for Sub2API that detects upstream image policy violations and applies a fixed monetary penalty to the downstream user. The plugin runs as a standalone sidecar daemon and interacts only with Sub2API's existing Admin APIs. It does not modify Sub2API source code, request routing, or user status.

The punishment scope is intentionally narrow:

- Detect only explicit upstream image policy violation codes:
  - `content_policy_violation`
  - `auto_suspected_policy_violation`
- Apply only one action:
  - fixed-amount balance deduction
- Do not disable users, revoke API keys, or change user status

The design prioritizes low false-positive risk, idempotent execution, upgrade compatibility, and operational simplicity.

## Goals

- Detect upstream image policy violation events from Sub2API Admin APIs without touching Sub2API code.
- Map each violation to the responsible downstream `user_id`.
- Deduct a configurable fixed penalty amount per violating downstream request.
- Ensure the same downstream request is penalized at most once.
- Preserve evidence for audit and reconciliation.
- Support safe dry-run rollout before real deductions are enabled.

## Non-Goals

- No user banning, API key disabling, or status mutation.
- No direct database access to Sub2API.
- No modification of gateway forwarding logic or request latency.
- No fuzzy punishment of generic policy-related errors.
- No attempt to infer violations when explicit violation codes are absent.

## Why This Design

Sub2API already exposes the required primitives:

- Upstream error list and detail APIs
- System log query API
- Admin user balance adjustment API

Using these APIs keeps the plugin isolated from Sub2API internals and resilient to upstream architectural changes, as long as those APIs remain compatible.

## Data Sources

### Primary Source

`GET /api/v1/admin/ops/upstream-errors`

This is the primary polling endpoint because it is purpose-built for upstream-provider failures and already returns correlation fields needed for punishment:

- `user_id`
- `client_request_id`
- `request_id`
- `platform`
- `message`
- `status_code`

### Detail Confirmation Source

`GET /api/v1/admin/ops/upstream-errors/:id`

This endpoint is used to confirm the violation from structured detail fields:

- `upstream_error_message`
- `upstream_error_detail`
- `upstream_errors`

Only explicitly confirmed violations are punishable.

### Fallback Evidence Source

`GET /api/v1/admin/ops/system-logs`

This endpoint is not the main detection source. It is used only as a fallback evidence source when detail data is incomplete and additional context is needed for audit or troubleshooting.

## Architecture

The plugin runs as an external daemon with five internal modules:

1. `poller`
   Queries Sub2API `upstream-errors` on a fixed cadence.
2. `classifier`
   Confirms whether an event contains one of the configured violation codes.
3. `deduper`
   Guarantees one punishment per downstream request.
4. `penalty`
   Calls Sub2API balance adjustment API with an idempotency key.
5. `audit_store`
   Persists processed events, punishment state, retry state, and evidence references.

The plugin does not share process space, memory, or runtime dependencies with Sub2API.

## End-to-End Flow

1. Poll `GET /api/v1/admin/ops/upstream-errors` using a lookback window.
2. Filter candidate rows whose summary text contains `policy_violation`.
3. Fetch each candidate detail with `GET /api/v1/admin/ops/upstream-errors/:id`.
4. Confirm whether any supported explicit violation code appears in detail fields.
5. Resolve the punishment dedupe key.
6. Check local audit store for existing processed state.
7. If not yet penalized, call:
   - `POST /api/v1/admin/users/:id/balance`
8. Store the final result and evidence references.
9. Retry transient failures with backoff.

## Violation Classification

### Punishable Codes

Only these exact codes are punishable:

- `content_policy_violation`
- `auto_suspected_policy_violation`

### Match Order

The classifier checks fields in this order:

1. `upstream_error_message`
2. `upstream_error_detail`
3. `upstream_errors` JSON payload
4. list item `message`

If any field contains one of the exact configured codes, the event is punishable.

### Conservative Rule

If the plugin cannot confirm one of the exact configured codes, it must not punish. It may record the event as ignored for visibility, but it must not deduct balance.

This preserves the safety rule:

- prefer missed punishment over false punishment

## Correlation and De-Duplication

Sub2API exposes both `request_id` and `client_request_id`.

- `client_request_id` identifies the downstream request lifecycle and is the preferred punishment identity.
- `request_id` may reflect an upstream request and can vary across retries or account failover within one downstream request.

### Primary Dedupe Key

`penalty_key = client_request_id`

### Fallback Dedupe Key

If `client_request_id` is empty:

`penalty_key = user_id + ":" + request_id`

### Skip Rule

If neither a usable `client_request_id` nor a usable `user_id + request_id` pair exists, the plugin must skip punishment and persist a skipped audit record such as `skipped_missing_identity`.

### Result

The same downstream request is penalized at most once, even if Sub2API recorded multiple upstream attempts for that request.

## Punishment Action

The only supported punishment action is a fixed balance deduction:

`POST /api/v1/admin/users/:id/balance`

Request body shape:

```json
{
  "balance": 1.00,
  "operation": "subtract",
  "notes": "image policy violation; code=content_policy_violation; client_request_id=...; request_id=...; ops_error_id=..."
}
```

The penalty amount is configurable and can be changed without code changes.

The plugin must not call:

- `PUT /api/v1/admin/users/:id` to disable users
- any API that changes user status

## Idempotency

The plugin must send a deterministic idempotency key on every balance adjustment:

`Idempotency-Key: punishment:<penalty_key>`

This guarantees that retries caused by timeout, process restart, or duplicate polling do not create duplicate deductions if Sub2API receives the same punishment request more than once.

## Local Audit Store

The plugin needs a local persistent state store. SQLite is sufficient for the first version.

### Minimum Table Shape

Suggested fields:

- `penalty_key`
- `user_id`
- `ops_error_id`
- `client_request_id`
- `request_id`
- `violation_code`
- `penalty_amount`
- `status`
- `idempotency_key`
- `notes`
- `created_at`
- `updated_at`
- `last_error`

### State Machine

- `detected`
- `penalizing`
- `penalized`
- `failed_retryable`
- `failed_permanent`
- `skipped_missing_identity`
- `ignored_unmatched_policy_text`

The plugin should write the audit row before attempting the balance deduction. This ensures crash recovery can resume from stored state instead of relying on memory.

## Polling Strategy

### Recommended Defaults

- poll interval: `5s`
- lookback window: `2m`
- page size: `100`

### Reasoning

The polling window should be wider than the poll interval to tolerate:

- log ingestion delay
- temporary API failures
- process restart

Repeated scanning of the same recent time range is acceptable because the punishment layer is deduplicated.

### Candidate Query

A practical first query is:

`GET /api/v1/admin/ops/upstream-errors?view=all&page=1&page_size=100&q=policy_violation`

Additional filters such as `platform=openai` or selected status codes may be added later if production data shows they reduce noise without excluding valid punishable events.

## Configuration

The plugin should be configurable entirely through environment variables or a config file.

Suggested settings:

```text
SUB2API_BASE_URL=
SUB2API_ADMIN_EMAIL=
SUB2API_ADMIN_PASSWORD=

POLL_INTERVAL=5s
LOOKBACK_WINDOW=2m
PAGE_SIZE=100

PENALTY_ENABLED=true
PENALTY_AMOUNT=1.00
PENALTY_CURRENCY=USD

MATCH_CODES=content_policy_violation,auto_suspected_policy_violation

STATE_DIR=./data
SQLITE_PATH=./data/punishment.db

HTTP_TIMEOUT=10s
MAX_RETRIES=5
RETRY_BACKOFF=2s
RETRY_BACKOFF_MAX=60s

LOG_LEVEL=info
DRY_RUN=false
```

## Runtime Modes

Two runtime modes are sufficient:

### `daemon`

Continuous polling and automated punishment. This is the normal production mode.

### `once`

One-shot backfill over a bounded time window. This is useful for:

- testing
- replay
- missed-event recovery
- incident analysis

## Failure Handling

### Poll Failure

If list polling fails, the plugin logs the error and retries on the next cycle. No punishment state is changed.

### Detail Fetch Failure

If detail fetch fails for a candidate, the plugin stores a retryable audit record and retries later.

### Punishment Failure

Failure handling is split by class:

- transient failures such as timeouts, 429, or 5xx:
  - mark `failed_retryable`
  - retry with exponential backoff
- permanent failures such as malformed request or invalid user:
  - mark `failed_permanent`
  - stop retrying

### Crash Recovery

On startup, the daemon should scan local audit rows in retryable or in-progress states and reconcile them. Because the balance request uses a deterministic idempotency key, reissuing the request is safe.

## Evidence and Notes

The punishment note written to Sub2API should be standardized for later reconciliation.

Recommended format:

`image policy violation; code=<code>; client_request_id=<id>; request_id=<id>; ops_error_id=<id>`

This note is short, machine-parseable enough for later tooling, and useful in finance and support workflows.

## Safety Rules

The plugin must skip punishment in the following cases:

- `user_id` is missing or invalid
- exact supported violation code cannot be confirmed
- no safe dedupe identity can be built
- plugin is in `DRY_RUN=true`

The plugin should only punish when it can defend the decision from stored evidence.

## Observability

The plugin should emit its own structured logs with at least:

- poll cycle start and end
- candidate count
- confirmed violation count
- punished count
- skipped count
- retry count
- API error count

Optional counters or metrics may be added later, but they are not required for the first version.

## Rollout Plan

### Phase 1: Dry Run

- Enable daemon with `DRY_RUN=true`
- Store all would-be punishments locally
- Verify that the plugin correctly identifies:
  - user
  - violation code
  - dedupe key
  - balance note

### Phase 2: Limited Real Deductions

- Enable real deductions for a controlled period
- Review reconciliation between local audit rows and Sub2API balance history

### Phase 3: Normal Operation

- Keep periodic audit review
- Use replay mode to recover any missed punishments after outages

## Test Strategy

### Unit Tests

- classifier exact-match behavior
- dedupe key selection
- state machine transitions
- note formatting

### Integration Tests

- mocked `upstream-errors` list and detail APIs
- mocked `users/:id/balance` API
- transient failure retries
- deterministic idempotency key reuse

### Loop Tests

- wide lookback with repeated polling does not double-charge
- restart resumes incomplete work
- delayed error appearance is still captured

## Operational Commands

The first version should include at least these operator-friendly commands:

- `daemon`
- `once --since <duration>`
- `replay --since <duration>`
- `list-failed`

These are enough for normal operation and incident response.

## Final Recommendation

The recommended first implementation is:

- use `upstream-errors` as the primary detection source
- use `upstream-errors/:id` for confirmation
- use `system-logs` only as a fallback evidence source
- punish only exact configured codes
- deduct a configurable fixed amount
- dedupe on `client_request_id`
- use deterministic idempotency keys
- default to safe skipping when evidence is incomplete

This version is conservative, operationally simple, and aligned with the original requirement for a non-invasive external Sub2API punishment plugin.
