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

- Container metadata and lifecycle events come from the Docker API over the
  local unix socket.
- Metrics are read directly from the cgroup v2 tree and `/proc`, which is far
  cheaper than the Docker stats API and also gives throttling and OOM counts.

So `dop` must run on the Docker host itself, on a system using cgroup v2, as a
user who can read the Docker socket. Remote daemons, rootless Docker and
Docker Desktop are not supported yet.

## Build

    go build ./cmd/dop

## Usage

    dop                 interactive
    dop -b -n 1         print the table once and exit
    dop -s cpu -o       sort by CPU, running containers only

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
| `-host unix://PATH` | Docker socket (default `$DOCKER_HOST` or `/var/run/docker.sock`) |

### Keys

| Key | Action |
|---|---|
| `↑` `↓` `j` `k`, `PgUp` `PgDn`, `Home` `End` | move |
| `space`, `enter` | fold or unfold the project under the cursor |
| `<` `>` | change the sort column |
| `i` | invert the sort order |
| `/` | filter; `enter` keeps it, `esc` clears it |
| `t` | toggle between project tree and flat list |
| `o` | toggle running containers only |
| `q` | quit |

### Reading the table

- **CPU%**: 100 is one full core.
- **CPU/LIMIT, MEM/LIMIT**: usage against the container's own limit; empty
  when no limit is set. `T` marks a container whose CPU was throttled since
  the last update, `!` one that has had OOM kills.
- **MEM**: memory without reclaimable page cache, as `docker stats` reports it.
- **HEALTH**: the health check result, empty for containers without one. A
  project row shows the worst health among its containers.
- **NET**: `host` for containers on the host network, whose traffic cannot be
  told apart from the host's.
- **STATE**: `↻N` is the restart count.
- Project rows show sums of their visible containers.

## Development

Tasks are tracked in the repository with [gittoc](https://github.com/dpiegdon/gittoc):
`git toc list`.

    go vet ./... && go test ./...

Docker is not needed for development. `cmd/dopfake` serves a fake daemon and
maintains a fake cgroup and proc tree with a small changing scenario:

    go run ./cmd/dopfake /tmp/dopfake      # prints the dop command line to use
