# sub2api-punishment

Standalone sidecar for fixed-amount punishment of explicit upstream image policy violations in Sub2API.

## Commands

- `go run ./cmd/sub2api-punishment once`
- `go run ./cmd/sub2api-punishment daemon`
- `go run ./cmd/sub2api-punishment replay 30`
- `go run ./cmd/sub2api-punishment list-failed`

## Required Environment Variables

- `SUB2API_BASE_URL`
- `SUB2API_ADMIN_EMAIL`
- `SUB2API_ADMIN_PASSWORD`

## Safe Rollout

Start with `DRY_RUN=true` and verify local SQLite records before enabling live balance deductions.
