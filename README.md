# dop

A `top` for Docker containers, grouped by compose project. Read-only.
Changes per release: [CHANGELOG.md](CHANGELOG.md).

```
dop  [1 containers] 2 networks 3 volumes 4 images  6 containers (6 running)   CPU 3.1 of 8 cores   MEM 4.9G/16G  sort: cpu↓
NAME                 STATE          HEALTH      CPU%↓ CPU/LIMIT     HISTORY     MEM MEM/LIMIT       NET rx/tx    DISK r/w  PSI    PIDS PUB
▼ shop               4/4 up         healthy      256% T             ▅▆▇█▇▆▇█   2.3G !               1.9M/4.4M    1.2M/14M  62%     150   4
  ├ ▼ web ×2         2/2 up         healthy      120%               ▆▇█▇▆▇██   741M                 870K/3.4M    3.0K/27K   3%      47   4
  │   ├ web-2        up 3h          healthy       68% ██░░░ 2       ▇██▇▆▇██   393M ██░░░ 1.0G      420K/1.6M    1.0K/12K   2%      24   2
  │   └ web-1        up 3h          healthy       52% █░░░░ 2       ▆▇█▇▆▅▆▇   348M ██░░░ 1.0G      450K/1.8M    2.0K/15K   2%      23   2
  ├ db               up 2d          healthy       82%               ▅▆█▇▆▇██   1.4G █████ 1.5G !    900K/650K    1.2M/14M  15%      36
  └ worker           up 14s ↻8 ●                  50% █████ 0.5 T   ████████   155M                   30K/25K       0/40K  62%  61/100
▶ (standalone)       2/2 up         unhealthy      2%               ▃▃▄▃▃▃▄▃    68M                 2.1K/1.1K    10K/5.0K   0%      11   1
```

## Requirements

- Linux, and a user who can read the Docker socket.
- For all metrics: cgroup v2, run on the Docker host, as root. Otherwise see
  [Data sources](#data-sources).
- Build: the Go version named in `go.mod`.

    go build ./cmd/dop

## Data sources

Metadata and events come from the Docker API. Metrics come from one of:

| Source | Used when | Missing |
|---|---|---|
| `cgroup`: cgroup v2 tree and `/proc` | default | |
| `api`: Docker stats API | `tcp://` host, or no container's cgroup is readable (rootless Docker, Docker Desktop) | host usage, OOM counts, memory breakdown, pressure, bridge traffic; per process: CPU, I/O, in-container PID, user name |

`--source` forces one. With `api` the container view's title shows
`(stats API)`. `tcp://` is
plain HTTP unless `DOCKER_TLS_VERIFY` (TLS, server verified) or only
`DOCKER_CERT_PATH` (TLS, server not verified) is set. `DOCKER_CERT_PATH`,
default `~/.docker`, holds `ca.pem`, `cert.pem` and `key.pem`.

A value that cannot be read for lack of permission shows as `?` (USER:
the UID with `?`), a sum that leaves such values out starts with `≥`, and
the title of the container and process views says `limited (not root)`, as
root `limited (permissions)`. Without root this concerns other users'
processes:
container network counters, process I/O, user names, and per-network
traffic of containers on several networks.

## Usage

    dop                      interactive
    dop -b -n 1              print the container table once
    dop -bjn 1               the same as JSON
    dop -b -n 1 -c NAME      print the processes of one container

| Option | Meaning |
|---|---|
| `-H`, `--host` | Docker daemon address |
| `-d`, `--delay` | time between updates |
| `-s`, `--sort`, `-r`, `--reverse` | sort column and order |
| `-o`, `--running` | only running containers |
| `-f`, `--filter` | only containers matching a text |
| `-F`, `--flat` | no grouping by compose project |
| `-b`, `--batch` | [batch output](#batch-output); with `-n` updates, `-j` as JSON, `-c` the processes of a container |
| `-M`, `--no-mouse` | no mouse support; also `DOP_MOUSE=off` |
| `-v`, `--version` | print the version |

`dop --help` lists all options with their values and defaults.

## Keys

Everywhere:

| Key | Action |
|---|---|
| `1` `2` `3` `4` | containers, networks, volumes, images |
| `tab`, `shift+tab` | next, previous view |
| `↓` `↑` or `j` `k`, `PgDn` `PgUp`, `End` `Home` or `G` `g` | move the cursor |
| `/` | filter a list: `enter` keeps it, `esc` clears it. While typing: `ctrl+u` clears the text, `esc` cancels the change |
| `i` | details of the row; in the process view, of the container |
| `e` | event pane on or off; in container details: environment values |
| `a` | rates, totals since the switch, totals since start; see [Totals](#totals) |
| `q` | back; quit from a top-level view |
| `esc`, `backspace`, `h` | back |
| `←` `→` | in tables: scroll the columns after the first; elsewhere back and `enter` |
| `?` | all keys |
| `ctrl+c` | quit; while typing: cancel the input |

The cursor starts hidden. `↓` shows it; `↑` on the first row hides it, as
does `esc` in a top-level view.

Mouse:

| Action | Effect |
|---|---|
| click | put the cursor on the row; on a view's name in the title: switch to it |
| click on `▼` `▶` | fold or unfold the group |
| double click | as `enter` |
| right button | back, as `esc` |
| click on a column title | sort by that column; on the sort column: reverse the order |
| click on a hint in the last line | as its key; in `↑↓` and `<>` each key by itself |
| wheel | move the cursor by one row, text screens (logs, JSON, help) by 3 lines; on the title: next, previous view |
| `alt`+wheel, sideways wheel | scroll the columns, as `←` `→`. `shift`+wheel too where the terminal passes it on; most keep `shift` for selecting text |

With mouse support on, most terminals select text only with `shift` held.

| View | Key | Action |
|---|---|---|
| containers | `enter` | processes of the container; on a group row: fold |
| containers, processes | `l` | follow the container's log; on a project or service row: the logs of all its containers |
| containers, networks, volumes | `space` | fold the project or service at the cursor |
| all lists | `<` `>` or `,` `.` | previous, next sort column |
| all lists | `r` | reverse the sort order |
| containers | `t`, `f` | project tree or flat list |
| containers | `o` | running containers only |
| containers | `c` | clear the `!` marker of the row at the cursor; of all rows when the cursor is hidden |
| processes | `t` | process tree or flat list |
| processes | `T` | threads below their process, on or off |
| networks, volumes, images | `enter` | details of the row; on a group row: fold |
| volumes, images | `u` | unused only: those no container uses |
| details | `enter`, `→` | follow the link at the cursor (lines marked `→`) |
| details | `i`, `I` | raw inspect JSON; again: back to the details |
| details, JSON | `/`, `n` `N` | search; next, previous match. `esc` clears the search |
| container details | `e` | show or mask environment values |
| logs | `/` | search, instead of filter: `enter` jumps to the nearest match at or above the current line, `esc` clears it |
| logs | `n` `N` | next newer, older match |
| logs | `&` | filter lines |
| logs | `S` | all lines since the container's last start; again: the last lines |
| logs | `esc` | clear the search, then the filter, then back |
| logs | `f` | pause or resume following |
| logs | `G`, `End` | newest line, and follow |

Filters are case-insensitive substrings: containers match on name, project
and image; processes on command line, or exactly on PID; networks and
volumes on name, driver and project; images on their tags.

## Containers

Rows are compose projects, their services with more than one container
(`web ×2`), and containers. Containers without a project are under
`(standalone)`, last. Group rows sum their visible containers. Columns that do not fit the terminal are dropped,
least important first. `→` then scrolls: NAME stays, followed by the columns
after the scrolled ones in order; `←` scrolls back. `‹` and `›` after NAME
mark hidden columns on that side. The process and resource tables scroll the same way.

| Column | Content |
|---|---|
| STATE | `up` with uptime, `exited (code)`, or the Docker state; `↻N`, `●`, see [Markers](#markers). Groups: running/total |
| HEALTH | health check result; empty without a health check. Groups: the worst of their containers |
| CPU% | 100 = one core; `TIME` in the totals modes: CPU time |
| CPU/LIMIT | usage against the CPU limit in cores; `T`, see [Markers](#markers) |
| HISTORY | CPU% of the last 8 updates, scaled to their peak, at least 10 % |
| MEM | memory without inactive page cache, as `docker stats` |
| MEM/LIMIT | usage against the memory limit; `!`, see [Markers](#markers) |
| NET rx/tx | bytes/s over all interfaces but `lo`; `host` in host network mode |
| DISK r/w | bytes/s read and written |
| PSI | [pressure](#memory-and-pressure): the highest `some` 10 s average of CPU, memory and I/O; yellow from 10 %, red from 40 %, a dim `0%` below 0.5 %; empty when unknown: no pressure data from the kernel, `api` source, not running. Groups: the highest of their containers |
| PIDS | tasks, with the limit if one is set; as wide as its longest value |
| PUB | host ports reachable from other hosts: published, not on loopback only. Groups: the sum |

Limit bars are green, yellow from 70 % and red from 90 %, as is the host's
CPU and memory usage in the title. Limit columns are empty when no limit is
set.

## Markers

| Marker | Where | Meaning |
|---|---|---|
| `▼` `▶` | group rows | unfolded, folded |
| `×N` | service rows | N containers of the service |
| `↻N` | STATE | restarted N times |
| `●` | STATE | an event in the last 5 s |
| `T` | CPU/LIMIT | throttled at the CPU limit in the last 10 s |
| `!` | MEM/LIMIT | OOM kills since the container started, or since `c` |
| `host` | NET rx/tx | host network mode: no counters of its own |
| `?` | any value | not readable for lack of permission |
| `≥` | group sums | some containers' values were not readable |
| `…` | volume SIZE | not computed yet |
| `→` | details | a link to follow with `enter` |
| `‹` `›` | header, after NAME | columns hidden on that side |
| `(stats API)` | title | metrics come from the `api` source |
| `limited (…)` | title | some values were not readable |

Group rows show `T` and `!` when any of their containers does. `T` in
batch output covers the last update only.

## Totals

`a` cycles the usage columns of the container, process and network views
and of network details through three modes:

1. rates (default),
2. totals since the switch: amounts since `a` entered this mode,
3. totals since start: the cumulative counters since the container, process
   or interface started.

The views' titles say `totals since HH:MM:SS` or `totals since start`. Totals
replace CPU% by `TIME`, CPU time like `12.3s`, `4m05s`, `1h23m`, `2d03h`;
NET rx/tx and DISK r/w by bytes; in the process view READ/s and WRITE/s by
`READ` and `WRITE`; in the network view and network details the traffic by
bytes. Sorting follows the values shown. Since start, a container's NET and
DISK are what `docker stats` shows as NET I/O and BLOCK I/O; host interface
totals count since the interface was created. A container restarted after
the switch counts from its start. Processes and network members first shown
after the switch count from then. Processes from the `api` source have no
totals.

## Processes

Processes in the container's cgroup, including nested cgroups.

| Column | Content |
|---|---|
| PID, NSPID | PID on the host and inside the container |
| USER | effective user, by the container's /etc/passwd; the UID where that is not readable |
| S | process state |
| CPU% | 100 = one core; `TIME` in the totals modes: CPU time |
| RSS | resident memory |
| THR | threads |
| READ/s, WRITE/s | storage I/O; `READ`, `WRITE` in the totals modes: bytes |
| COMMAND | command line; `[name]` for kernel threads and zombies |

Sort columns: `cpu` (default), `mem`, `pid`, `read`, `write`, `name`.

`T` lists the threads of each process with more than one below it, as
`{name}` with their thread ID in PID, state and CPU; sorted like the
processes, in the tree before the child processes. A filter that matches a
process keeps all its threads, else the matching threads with their
process. At most 1024 threads per process are listed. Source `cgroup` only.

## Networks, volumes, images

Networks and volumes are grouped by compose project.

| View | Column | Content |
|---|---|---|
| networks | DRIVER, SUBNET, GATEWAY | `+N`: further subnets |
| networks | FLAGS | `internal` |
| networks | CTRS | attached containers |
| networks | TRAFFIC rx/tx | bytes/s, or bytes in the totals modes, on the host bridge interface (`br-<id>`, `docker0` or a configured name); bridge networks only |
| volumes | SIZE | computed by the daemon when the view is opened, at most once a minute; `…` until known |
| volumes | USED BY, STATUS | containers mounting it; `unused` |
| images | IMAGE, ID, SIZE, AGE | first tag, `+N`: further tags |
| images | CTRS | containers created from this image, running or not |
| images | STATUS | `dangling`: untagged; `unused`; `N outdated`: containers created from this tag whose image is older |

Sort keys, the first being the default; networks and volumes are sorted
within their project:

| View | Sort keys |
|---|---|
| networks | `name`, `containers`, `traffic` |
| volumes | `name`, `size`, `used by` |
| images | `name` (first tag), `size`, `age` (newest first), `containers` |

Unknown values and, by name, untagged images come last in either direction.

## Details

Details of a container, network, volume or image, updated live. Links lead
to related objects: a container's image, volumes and networks; a network's,
volume's or image's containers. Published ports are yellow when reachable
from other hosts, plain on loopback only, dim when not published. Network
details show each container's traffic on that network (source `cgroup`
only); for containers on several networks this needs permission to read
`/proc/PID/root` (root). Environment values are masked until `e`; the raw
JSON is not masked.

### Memory and pressure

Details of a running container show, from its cgroup:

- **Memory**: `current`, all memory charged, unlike MEM with inactive page
  cache; `peak`; `anon`, `file` (page cache), `shmem` (part of `file`),
  `kernel` and `sock` with their share of `current`; `swap` with its limit;
  `events`, the `memory.events` counters: `max` counts hits of the memory
  limit, `oom_kill` killed processes.
- **Pressure**: percentage of time in which `some` or all (`full`) tasks
  waited for CPU, memory or I/O, averaged over 10, 60 and 300 s. Needs a
  kernel with PSI enabled.

Values the kernel does not provide are left out.

## Logs

The last 200 lines of the container's log, then new ones as they arrive; at
most 5000 are kept. `S` reloads the log from the container's last start, with
at most 200000 lines; in either case at most 64 MiB of text. The title
says when older lines were dropped. Moving the
cursor, jumping to a match or `f` pauses following, `f` or `G`
resumes it. stderr is yellow; ANSI colours are stripped. The stream ends when
the container stops.

On a project or service row, the logs of its visible containers are merged,
each line prefixed with the container name, starting with the last 200 lines
divided among the containers, at least 20 each. Containers of the project or
service started later join with their new lines. With `S`, each container's
log begins at its own last start.

`/` highlights all matches in the text of the lines; a highlighted `…` stands
for a match in the part cut off. The title counts the matching lines. `n` and
`N` do not wrap around. `&` shows only matching lines, in merged logs also
those whose container name matches; a search then covers the lines shown. Both
are case-insensitive substrings.

## Events

Docker events since `dop` started, newest first, at most 500: container
start, die (with exit code), kill (with signal), OOM, health changes;
network connects and disconnects; volume and image changes.

## Batch output

`-b` prints the container table as text, 140 columns wide and without
HISTORY, once per update; the first after one delay. `-c` prints the
processes of one container instead, given by container name (`shop-db-1`,
not the service name shown in the tree) or ID prefix. The exit status is 1
on an error.

`-j` prints one JSON document per update, on one line:

- `time`, `error`, `host` (`cpus`, `cpu_percent`, `mem_total_bytes`,
  `mem_used_bytes`) and `containers`, a flat list in table order.
- Per container: `id`, `name`, `project`, `service`, `image`, `state`,
  `health`, `exit_code` or `started_at`, `restart_count`, and `ports`
  (`host_ip`, `host_port`, `container_port`, `proto`, `reachable`).
- Usage: `cpu_percent`, `cpu_limit_cores`, `throttled_periods`,
  `mem_usage_bytes`, `mem_limit_bytes`, `oom_kills`, `pids`, `pids_limit`,
  `net_rx_bytes_per_sec`, `net_tx_bytes_per_sec`,
  `disk_read_bytes_per_sec`, `disk_write_bytes_per_sec`.
- [Totals](#totals) since start: `cpu_seconds`, `net_rx_bytes`,
  `net_tx_bytes`, `disk_read_bytes`, `disk_write_bytes`.
- `memory`: `current_bytes`, `peak_bytes`, `anon_bytes`, `file_bytes`,
  `active_file_bytes`, `inactive_file_bytes`, `shmem_bytes`,
  `kernel_bytes`, `sock_bytes`, `swap_bytes`, `swap_limit_bytes`, and
  `events` with `low`, `high`, `max`, `oom`, `oom_kill`.
- `psi`: `cpu`, `memory`, `io`, each with `some` and `full` of `avg10`,
  `avg60`, `avg300`.

Unknown values and unset limits are omitted.

## Development

Tasks are tracked with [gittoc](https://github.com/dpiegdon/gittoc): `git toc list`.

    make check      # golangci-lint (.golangci.yml) and go test -race
    make fmt        # gofmt and goimports
    make build      # static ./dop

Versions follow [semver](https://semver.org); a release is the tag `vX.Y.Z`
and the `version` variable in `cmd/dop/main.go`. `make build` stamps the
binary from `git describe`. `dop --version` and the `?` screen show it.
[CHANGELOG.md](CHANGELOG.md) lists the changes of each release.

`cmd/dopfake` serves a fake Docker daemon with a fake cgroup and proc tree,
for development without Docker:

    go run ./cmd/dopfake DIR      # prints the dop command line to use

`--source`, `--cgroup-root` and `--proc-root` point `dop` at it.

## License

GPL-3.0-or-later, see [LICENSE](LICENSE). The vendored gittoc skill in
`.agents/skills/gittoc` has its own license.
