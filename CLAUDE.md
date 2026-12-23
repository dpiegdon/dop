# dop

`dop` is a top-like terminal monitor for Docker containers, grouped by compose
project. Go, read-only, local-first (metrics from cgroup v2 and /proc, metadata
and events from the Docker API).

## Task tracking

Use gittoc ('git toc'; skill in .agents/skills/gittoc/SKILL.md) for all task
tracking and planning instead of chat-only plans. Set GITTOC_OWNER to your
agent name before any mutating command.

Commit per ticket with `(T-n)` in the message; commit first, then close.

## Style

Documentation and code are precise and concise. State what something is or
does; leave out rationale unless a constraint would otherwise be broken.
Keep README.md in step with flags, keys and columns.
Add user-visible changes to CHANGELOG.md: one short point each, under the
next version.

## Layout

- `cmd/dop/` entry point and flags
- `cmd/dopfake/` dev-only fake Docker daemon plus fake cgroup/proc tree
- `internal/docker/` minimal Docker API client; containers, networks, volumes,
  images and the event log, kept current from the event stream
- `internal/fakedocker/` fake daemon used by tests and dopfake
- `internal/sample/` cgroup v2 and /proc sampler: containers, processes, host
- `internal/statsapi/` fallback metrics source on the Docker stats API
- `internal/collect/` joins model and metrics into snapshots; source fallback
- `internal/table/` rows, sorting, filtering, columns and formatting shared by
  the UI and batch output; no terminal code
- `internal/ui/` bubbletea TUI: a stack of screens (see the `screen` interface)
- `internal/batch/` non-interactive text and JSON output

## Build and test

    make check

`make check` runs golangci-lint (`.golangci.yml`) and `go test -race ./...`;
both must pass before a commit. `make fmt` formats, `make build` writes `./dop`.

Docker cannot run in the development container. Test against fakes: the
cgroup and proc roots are configurable (`--cgroup-root`, `--proc-root`), and
`go run ./cmd/dopfake DIR` serves a fake daemon to point `dop` at.

To drive the TUI in a test use a private tmux server (`tmux -L doptest ...`);
never `tmux kill-server` without `-L`, the agent session may itself run in tmux.
