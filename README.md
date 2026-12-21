# dop

A `top` for Docker containers, grouped by compose project.

`dop` shows what each container uses and how close it is to its limits: CPU,
memory, PIDs, disk and network rates, state and health. It is read-only: it
never starts, stops or changes anything.

```
dop  11 containers (10 running)   CPU 2.3 of 8 cores   MEM 6.1G/16G   sort: cpu↓
NAME              STATE        HEALTH    CPU% CPU/LIMIT     MEM MEM/LIMIT     NET rx/tx  DISK r/w  PIDS
▼ shop            5/5 up       healthy   171%              2.3G               1.3M/400K  12K/4.1M   105
  ├ web-1         up 3d        healthy    61% ██░░░ 2      410M ██░░░ 1.0G    600K/170K       0/0    12
  ├ worker        up 2m ↻3     healthy    50% █████ 0.5 T  120M               20K/5.0K        0/0 14/100
  └ db            up 3d        healthy    18%              1.3G █████ 1.5G !  20K/5.0K   12K/4.1M    31
▼ (standalone)    2/2 up       unhealthy   1%               95M                   0/0        0/0     9
```

## How it works

- Container metadata and lifecycle events come from the Docker API.
- Metrics are read directly from the cgroup v2 tree and `/proc`, which is far
  cheaper than the Docker stats API and also gives throttling counts, OOM
  kills and per-process data.

For the full picture `dop` therefore runs on the Docker host itself, on a
system using cgroup v2, as a user who can read the Docker socket.

When the cgroup tree of the daemon is not on this machine (a remote daemon
via `tcp://`, rootless Docker, Docker Desktop), `dop` falls back to the Docker
stats API by itself; the title then says `(stats API)`. That view is reduced:
no host usage, no OOM counts, no bridge traffic, and the process list has no
CPU or I/O rates. `-source cgroup` or `-source api` forces one or the other.
TLS-protected `tcp://` daemons are not supported.

## Build

    go build ./cmd/dop

## Usage

    dop                      interactive
    dop -b -n 1              print the container table once and exit
    dop -b -n 1 -json        the same as JSON, one document per update
    dop -b -n 1 -c NAME      print the processes of one container
    dop -s cpu -o            sort by CPU, running containers only

| Flag | Meaning |
|---|---|
| `-d 2s` | delay between updates (default 1s) |
| `-s KEY` | sort by `name`, `cpu`, `mem`, `net`, `disk` or `pids` |
| `-r` | reverse the sort order |
| `-o` | only running containers |
| `-f TEXT` | only containers whose name, project or image contains TEXT |
| `-flat` | no grouping by compose project |
| `-b` | batch mode: plain text to stdout |
| `-n N` | batch mode: stop after N updates |
| `-json` | batch mode: JSON instead of a table |
| `-c NAME` | batch mode: process list of one container (name or ID prefix) |
| `-host ADDR` | `unix://PATH` or `tcp://HOST:PORT` (default `$DOCKER_HOST` or `/var/run/docker.sock`) |
| `-source S` | `auto` (default), `cgroup` or `api` |

### Views

`1` containers, `2` networks, `3` volumes, `4` images; `tab` cycles. Networks
and volumes are grouped by compose project like containers.

From any list, `i` (or `enter` where there is nothing else to open) shows the
details of the row. Lines marked `→` in a detail pane are links: `enter`
follows them, for example from a container to its network and on to the other
containers attached to it; `esc` walks back.

### Keys

| Key | Action |
|---|---|
| `↑` `↓` `j` `k`, `PgUp` `PgDn`, `Home` `End` | move the cursor; it starts hidden, and `↑` from the first row or `esc` hides it again |
| `enter` on a container | its processes |
| `i` | details of the row; inside, `I` shows the raw inspect JSON and `e` reveals environment values |
| `space` | fold or unfold the project or service under the cursor |
| `<` `>` | change the sort column |
| `r` | reverse the sort order |
| `/` | filter; `enter` keeps it, `esc` clears it |
| `t` | containers: project tree or flat list; processes: process tree |
| `o` | toggle running containers only |
| `e` | toggle the event pane |
| `esc` | back |
| `q` | quit |

### Reading the container table

- **CPU%**: 100 is one full core.
- **CPU/LIMIT, MEM/LIMIT**: usage against the container's own limit; empty
  when no limit is set. `T` marks a container whose CPU was throttled since
  the last update, `!` one that has had OOM kills.
- **HISTORY**: CPU usage over the last few updates, scaled to its own peak.
- **MEM**: memory without reclaimable page cache, as `docker stats` reports it.
- **HEALTH**: the health check result, empty for containers without one. A
  project row shows the worst health among its containers.
- **NET**: `host` for containers on the host network, whose traffic cannot be
  told apart from the host's.
- **STATE**: `↻N` is the restart count; `●` marks a container that had an
  event (start, die, health change, ...) in the last few seconds.
- Project rows show sums of their visible containers. A service with several
  replicas gets a row of its own, `web ×3`.
- Columns that do not fit a narrow terminal are left out, least important
  first.

### Processes

The process view lists the processes of one container from its cgroup:
host PID, PID inside the container, numeric user ID, state, CPU, resident
memory, threads, disk I/O rates and the command line. Disk I/O of processes
owned by other users needs root; without it those columns stay empty.

### Events

The event pane shows what the Docker daemon reported since `dop` started:
containers starting, dying (with exit code), being killed, health changes,
network connects, image pulls and so on, newest first.

## Development

Tasks are tracked in the repository with [gittoc](https://github.com/dpiegdon/gittoc):
`git toc list`.

    go vet ./... && go test ./...

Docker is not needed for development. `cmd/dopfake` serves a fake daemon and
maintains a fake cgroup and proc tree with a small changing scenario:

    go run ./cmd/dopfake /tmp/dopfake      # prints the dop command line to use
