# Repository Guidelines

## Project Structure & Module Organization

This is a Go service called `sub2api-punishment`. The entrypoint is `cmd/sub2api-punishment/main.go`. Core logic lives under `internal/`:

- `internal/app/` orchestrates polling, replay, logging, and penalty flow.
- `internal/config/` loads and validates environment variables.
- `internal/policy/` classifies upstream errors and builds penalty keys/notes.
- `internal/state/` stores audit records in SQLite.
- `internal/sub2api/` contains the admin login and API client.

Design notes and rollout docs are in `docs/superpowers/specs/` and `docs/superpowers/plans/`. The root `README.md` is the operator-facing guide.

## Build, Test, and Development Commands

- `go test ./...` runs the full test suite.
- `go build -o bin/sub2api-punishment ./cmd/sub2api-punishment` builds the daemon binary.
- `go run ./cmd/sub2api-punishment once` runs one scan cycle.
- `go run ./cmd/sub2api-punishment daemon` starts the long-running loop.
- `go run ./cmd/sub2api-punishment list-failed` shows failed penalty records.

Use `DRY_RUN=true` for safe verification before enabling live deductions.

## Coding Style & Naming Conventions

Follow standard Go formatting: tabs for indentation, `gofmt` for formatting, and short package names. Prefer small, focused functions and table-driven tests. Keep exported names descriptive (`Config`, `Runner`, `Store`), and use lowercase package directories matching their responsibility.

## Testing Guidelines

Tests use Go’s built-in `testing` package. Name tests `TestXxx` and keep fixtures close to the package they verify. Add regression tests for behavior changes in `internal/app/`, `internal/policy/`, and `internal/state/`. Always run `go test ./...` before handoff.

## Commit & Pull Request Guidelines

Recent commits use short imperative prefixes such as `feat:`, `fix:`, and `docs:`. Keep commits focused and mention the user-visible change. PRs should include a concise summary, the commands you ran, and any rollout or config notes. If behavior or defaults changed, update `README.md` in the same change.

## Security & Configuration Tips

Never commit real credentials, `.env` files, or SQLite data. Runtime settings should come from environment variables or systemd `EnvironmentFile`. For production, confirm `SUB2API_BASE_URL`, `SUB2API_ADMIN_EMAIL`, and `SUB2API_ADMIN_PASSWORD` are set before starting the service.
