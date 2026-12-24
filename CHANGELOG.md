# Changelog

## Unreleased

- Process view: `<` `>` move through the sort keys in column order (T-47).

## 0.8.0 (2026-12-23)

- Title: the views form a bar, the current one cyan.
- Title: the note on unreadable values is `limited data (…)`, red, at the
  right.
- Process view: the title shows the container's limits, coloured; the tree
  is the default (T-46).

## 0.7.0 (2026-12-23)

- Process view: `T` lists the threads of each process below it (T-44).
- Mouse: a click on a hint in the last line acts as its key (T-45).
- Title: host CPU and memory usage are green, yellow or red.
- PIDS column is as wide as its longest value.

## 0.6.0 (2026-12-22)

- Fixed: files below a container's root are read safely; a FIFO, device
  node or symlink planted by a container is refused (T-40).
- Fixed: the process view on the stats API source caused a request loop
  (T-41).
- Requests to the daemon time out; a container whose inspect hangs no
  longer blocks the others (T-42).
- Log buffer is limited to 64 MiB of text (T-42).
- More untrusted text is cleaned: daemon errors, state, health, invisible
  and direction-changing characters (T-42).
- JSON from the stats API source omits unknown host usage and OOM kills
  instead of printing 0 (T-43).
- README corrected and shortened; new section on batch output (T-43).

## 0.5.1 (2026-12-22)

- PSI column shows a dim `0%` when pressure is known and idle.

## 0.5.0 (2026-12-22)

- Search with `/`, `n`, `N` in details and raw JSON (T-39).
- `i` toggles between details and raw JSON (T-39).
- Prompts: `ctrl+u` clears the text, `esc` cancels the change.

## 0.4.0 (2026-12-22)

- Mouse support: select, fold, double click, wheel, tabs, sort by a click
  on a column title; `-M` or `DOP_MOUSE=off` disables it (T-31).
- Command line with short and long options (T-32).
- Container details: memory breakdown and pressure; PSI column (T-33, T-34).
- Logs: search with highlights, `S` loads the log since the container's
  start (T-35, T-36).
- Networks, volumes, images: more sort keys, `u` for unused only (T-37).
- `←` `→` and `alt`+wheel scroll table columns; `f` toggles the flat list
  (T-38).

## 0.3.0 (2026-12-22)

- Totals: `a` cycles rates, totals since the switch, totals since start
  (T-30).
- Values not readable for lack of permission are marked `?`, sums `≥`
  (T-29).

## 0.2.0 (2026-12-21)

- PUB column: published ports reachable from other hosts; ports
  highlighted in details and listed in JSON (T-28).

## 0.1.0 (2026-12-21)

- Container table grouped by compose project, with limits, health, CPU
  history and markers for throttling and OOM kills.
- Process view, networks, volumes, images, details, raw JSON, event pane.
- Log tailing for a container or a whole project or service (T-16, T-22).
- Metrics from cgroup v2 and `/proc`, with the Docker stats API as
  fallback; TLS for `tcp://` daemons (T-17).
- Batch output as text or JSON.
