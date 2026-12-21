# dop

`dop` is a top-like terminal monitor for Docker containers, grouped by compose
project. Go, read-only, local-first (metrics from cgroup v2 and /proc, metadata
and events from the Docker API).

## Task tracking

Use gittoc ('git toc'; skill in .agents/skills/gittoc/SKILL.md) for all task
tracking and planning instead of chat-only plans. Set GITTOC_OWNER to your
agent name before any mutating command.

Commit per ticket with `(T-n)` in the message; commit first, then close.

## Layout

- `cmd/dop/` entry point and flags
- `cmd/dopfake/` dev-only fake Docker daemon plus fake cgroup/proc tree
- `internal/docker/` minimal Docker API client, container model, event handling
- `internal/sample/` cgroup v2 and /proc sampler, rate computation
- `internal/table/` grouping, sorting, filtering and formatting shared by UI and batch
- `internal/ui/` bubbletea TUI
- `internal/batch/` non-interactive text output

## Build and test

    go build ./... && go vet ./... && go test ./...

Docker cannot run in the development container. Test against fakes: the
cgroup and proc roots are configurable (`--cgroup-root`, `--proc-root`), and
`go run ./cmd/dopfake DIR` serves a fake daemon to point `dop` at.
