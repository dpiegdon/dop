package ui

import (
	"cmp"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
	"github.com/dpiegdon/dop/internal/table"
)

// detail shows everything known about one object, with links to the objects
// it is related to.
type detail struct {
	kind docker.Kind
	id   string // volume name for volumes

	name    string // last known, kept when the object goes away
	showEnv bool
	rows    []detailLine
	cols    []table.Col
	list    list
	find    finder
}

func newDetail(kind docker.Kind, id string) screen {
	s := &detail{kind: kind, id: id, name: id}
	if s.kind != docker.KindVolume {
		s.name = table.ShortID(id)
	}
	return s
}

func (s *detail) refresh(m *Model) {
	if s.kind == docker.KindNetwork {
		setNetworkFocus(m, s.id)
	} else {
		setNetworkFocus(m, "")
	}
	name, rows := detailLines(&m.snap, m.totals, s.kind, s.id, s.showEnv)
	if rows == nil {
		rows = []detailLine{{key: "gone", cell: table.Text(string(s.kind) + " is gone")}}
	} else {
		s.name = name
	}
	s.rows = rows
	s.cols = lineCols(m.width)
	keys := make([]string, len(rows))
	for i := range rows {
		keys[i] = rows[i].key
	}
	s.list.sync(keys, m.bodyHeight())
	s.find.count(s.texts())
}

func (s *detail) close(m *Model) { setNetworkFocus(m, "") }

// setNetworkFocus passes a changed focus to deps.SetNetworkFocus.
func setNetworkFocus(m *Model, networkID string) {
	if m.networkFocus == networkID {
		return
	}
	m.networkFocus = networkID
	if m.deps.SetNetworkFocus != nil {
		m.deps.SetNetworkFocus(networkID)
	}
}

// texts returns the lines as plain text, for searching.
func (s *detail) texts() []string {
	out := make([]string, len(s.rows))
	for i := range s.rows {
		out[i] = cellText(s.rows[i].cell)
	}
	return out
}

func (s *detail) capturing() bool { return s.find.search.typing }

func (s *detail) key(m *Model, msg tea.KeyMsg) (bool, tea.Cmd) {
	if s.find.key(msg, s.texts(), &s.list) {
		s.refresh(m)
		return true, nil
	}
	if !s.list.navigate(msg, m.bodyHeight()) {
		switch msg.String() {
		case "enter", "right":
			if i := s.list.index(); i >= 0 {
				if to := s.rows[i]; to.id != "" {
					m.push(newDetail(to.kind, to.id))
				}
			}
			return true, nil
		case "i", "I":
			return true, s.inspectRaw(m)
		case "e":
			if s.kind != docker.KindContainer {
				return false, nil
			}
			s.showEnv = !s.showEnv
		default:
			return false, nil
		}
	}
	s.refresh(m)
	return true, nil
}

// inspectRaw opens the raw view and returns the command that fills it.
func (s *detail) inspectRaw(m *Model) tea.Cmd {
	inspect := m.deps.InspectRaw
	if inspect == nil {
		return nil
	}
	heading := fmt.Sprintf("dop  %s: %s  (raw)", s.kind, table.Clean(s.name))
	view := &raw{heading: heading, text: []string{"loading…"}}
	m.push(view)
	kind, id := s.kind, s.id
	return func() tea.Msg {
		data, err := inspect(kind, id)
		return rawMsg{view: view, data: data, err: err}
	}
}

func (s *detail) title(*Model) string {
	return fmt.Sprintf("dop  %s: %s", s.kind, table.Clean(s.name)) + s.find.title()
}

func (s *detail) header(*Model) string { return "" }

func (s *detail) help(*Model) string {
	h := "? help  ↑↓ move  enter follow→links  / search  n next  N previous  i json  q back"
	switch s.kind {
	case docker.KindContainer:
		h += "  e env"
	case docker.KindNetwork:
		h += "  a totals"
	}
	return s.find.help(h)
}

func (s *detail) lines(m *Model, height int) []string {
	var out []string
	for i := s.list.offset; i < len(s.rows) && len(out) < height; i++ {
		out = append(out, m.foundLine(s.rows[i].cell, table.Plain, s.list.is(i), s.find.needle()))
	}
	return out
}

// lineCols lays out free-form lines in a single column.
func lineCols(width int) []table.Col {
	return table.Fit([]table.Col{{Width: 1, Flex: true}}, width)
}

// lineKeys returns list keys for n lines that never move.
func lineKeys(n int) []string {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

// rawMsg carries the answer to the request made by one raw view.
type rawMsg struct {
	view *raw
	data []byte
	err  error
}

// raw shows an object's inspect document as the daemon sent it.
type raw struct {
	heading string
	text    []string
	failed  bool
	cols    []table.Col
	list    list
	find    finder
}

func (s *raw) message(m *Model, msg tea.Msg) {
	res, ok := msg.(rawMsg)
	if !ok || res.view != s {
		return
	}
	text := strings.TrimRight(string(res.data), "\n")
	if s.failed = res.err != nil; s.failed {
		text = "error: " + res.err.Error()
	}
	s.text = strings.Split(text, "\n")
	for i := range s.text {
		s.text[i] = table.Clean(s.text[i])
	}
	s.refresh(m)
}

func (s *raw) refresh(m *Model) {
	s.cols = lineCols(m.width)
	s.list.sync(lineKeys(len(s.text)), m.bodyHeight())
	s.find.count(s.text)
}

func (s *raw) capturing() bool { return s.find.search.typing }

func (s *raw) key(m *Model, msg tea.KeyMsg) (bool, tea.Cmd) {
	switch {
	case s.find.key(msg, s.text, &s.list):
	case s.list.navigate(msg, m.bodyHeight()):
	case msg.String() == "i", msg.String() == "I":
		m.pop()
		return true, nil
	default:
		return false, nil
	}
	s.refresh(m)
	return true, nil
}

func (s *raw) title(*Model) string  { return s.heading + s.find.title() }
func (s *raw) header(*Model) string { return "" }
func (s *raw) help(*Model) string {
	return s.find.help("? help  ↑↓ move  / search  n next  N previous  i details  q back")
}

func (s *raw) lines(m *Model, height int) []string {
	base := table.Plain
	if s.failed {
		base = table.Bad
	}
	var out []string
	for i := s.list.offset; i < len(s.text) && len(out) < height; i++ {
		out = append(out, m.foundLine(table.Text(s.text[i]), base, s.list.is(i), s.find.needle()))
	}
	return out
}

// detailLine is one line of a detail screen; id is empty unless it is a link.
type detailLine struct {
	key  string // identifies the line across snapshots
	cell table.Cell
	kind docker.Kind
	id   string
}

// detailLines describes an object of snap. It returns nil lines when there is
// no such object.
func detailLines(snap *table.Snapshot, tot table.Totals, kind docker.Kind, id string, showEnv bool) (name string, lines []detailLine) {
	b := &detailBuilder{snap: snap, totals: tot, seen: map[string]int{}}
	switch kind {
	case docker.KindContainer:
		for _, e := range snap.Entries {
			if e.C.ID == id {
				b.container(&e, showEnv)
				return e.C.Name, b.lines
			}
		}
	case docker.KindNetwork:
		for _, n := range snap.Networks {
			if n.ID == id {
				b.network(n)
				return n.Name, b.lines
			}
		}
	case docker.KindVolume:
		for _, v := range snap.Volumes {
			if v.Name == id {
				b.volume(v)
				return v.Name, b.lines
			}
		}
	case docker.KindImage:
		for _, img := range snap.Images {
			if img.ID == id {
				b.image(img)
				return imageName(img), b.lines
			}
		}
	}
	return "", nil
}

// detailBuilder collects the lines of a detail screen.
type detailBuilder struct {
	snap    *table.Snapshot
	totals  table.Totals
	section string
	start   int // number of lines when the section began
	seen    map[string]int
	lines   []detailLine
}

// add appends a line. ident names it within its section; lines of the same
// name are told apart by their order.
func (b *detailBuilder) add(ident string, line detailLine) {
	key := b.section + "\x00" + ident
	line.key = fmt.Sprintf("%s\x00%d", key, b.seen[key])
	b.seen[key]++
	for i := range line.cell {
		line.cell[i].Text = table.Clean(line.cell[i].Text)
	}
	b.lines = append(b.lines, line)
}

// begin opens a section with its heading.
func (b *detailBuilder) begin(section string) {
	b.section = section
	b.add("", detailLine{cell: table.Styled(section, table.Bold)})
	b.start = len(b.lines)
}

// end closes a section, saying so if nothing was added to it.
func (b *detailBuilder) end() {
	if len(b.lines) == b.start {
		b.add("none", detailLine{cell: table.Styled("  none", table.Dim)})
	}
}

// row adds a labelled value.
func (b *detailBuilder) row(label string, value ...table.Span) {
	b.add(label, detailLine{cell: append(table.Text("  "+padLabel(label)), value...)})
}

// text adds a line without a label.
func (b *detailBuilder) text(ident, s string) {
	b.add(ident, detailLine{cell: table.Text("  " + s)})
}

// link adds a labelled value leading to another object.
func (b *detailBuilder) link(kind docker.Kind, id, label, value string, more ...table.Span) {
	if id == "" {
		b.row(label, append(table.Text(value), more...)...)
		return
	}
	cell := append(table.Styled("→ "+padLabel(label)+value, table.Bold), more...)
	b.add(string(kind)+":"+id, detailLine{cell: cell, kind: kind, id: id})
}

func padLabel(label string) string {
	return label + strings.Repeat(" ", max(13-runewidth.StringWidth(label), 2))
}

func plain(s string) table.Span { return table.Span{Text: s} }

var healthStyles = map[string]table.Style{
	"healthy":   table.Good,
	"starting":  table.Warn,
	"unhealthy": table.Bad,
}

func (b *detailBuilder) container(e *table.Entry, showEnv bool) {
	c := e.C
	b.row("name", plain(c.Name))
	b.row("id", plain(table.ShortID(c.ID)))
	var note []table.Span
	if slices.ContainsFunc(b.snap.Images, func(img *docker.Image) bool { return table.Outdated(c, img) }) {
		note = []table.Span{{Text: "  (newer image available locally)", Style: table.Warn}}
	}
	b.link(docker.KindImage, c.ImageID, "image", c.Image, note...)
	b.row("command", plain(c.Command))
	state := []table.Span{plain(c.State)}
	if c.Health != "" {
		state = append(state, plain(", "), table.Span{Text: c.Health, Style: healthStyles[c.Health]})
	}
	if !c.Running() && c.State != "created" {
		state = append(state, plain(fmt.Sprintf(", exit code %d", c.ExitCode)))
	}
	b.row("state", state...)
	b.row("restarts", plain(fmt.Sprintf("%d, policy %s", c.RestartCount, cmp.Or(c.RestartPolicy, "no"))))
	b.row("started", plain(b.when(c.StartedAt, "never")))
	if c.Project() != "" {
		b.row("project", plain(c.Project()))
	}
	if c.Service() != "" {
		b.row("service", plain(c.Service()))
	}
	b.row("limits", plain(limits(c)))

	if c.Running() && e.M.OK {
		b.memory(&e.M.Memory)
		b.pressure(&e.M.PSI)
	}

	b.begin("Mounts")
	for _, mount := range c.Mounts {
		volume, source := "", mount.Source
		if mount.Type == "volume" {
			volume, source = mount.Name, cmp.Or(mount.Name, mount.Source)
		}
		b.link(docker.KindVolume, volume, mount.Type, strings.TrimSpace(source+" → "+mountTarget(mount)))
	}
	b.end()

	b.begin("Ports")
	for _, p := range c.Ports {
		b.add("port", detailLine{cell: append(table.Text("  "), portSpan(p))})
	}
	b.end()

	b.begin("Networks")
	for _, ep := range c.Networks {
		b.link(docker.KindNetwork, ep.NetworkID, ep.NetworkName, endpointText(ep))
	}
	b.end()

	b.labels(c.Labels)

	b.begin("Environment")
	for _, env := range slices.Sorted(slices.Values(c.Env)) {
		name, _, hasValue := strings.Cut(env, "=")
		if hasValue && !showEnv {
			env = name + "=••••••"
		}
		b.text(name, env)
	}
	b.end()
}

// memory adds the section on m, without the values that are unknown; none
// if all are.
func (b *detailBuilder) memory(m *sample.Memory) {
	if *m == (sample.Memory{}) {
		return
	}
	b.begin("Memory")
	bytes := func(label string, v sample.Value, note string) {
		if v.OK {
			b.row(label, plain(table.Bytes(float64(v.N))+note))
		}
	}
	share := func(label string, v sample.Value, note string) {
		if !v.OK {
			return
		}
		s := table.Bytes(float64(v.N))
		if m.Current.N > 0 {
			s = fmt.Sprintf("%-4s %3.0f%%", s, float64(v.N)/float64(m.Current.N)*100)
		}
		b.row(label, plain(s+note))
	}
	bytes("current", m.Current, "")
	bytes("peak", m.Peak, "")
	share("anon", m.Anon, "")
	var split string
	if m.ActiveFile.OK && m.InactiveFile.OK {
		split = fmt.Sprintf("  active %s, inactive %s", table.Bytes(float64(m.ActiveFile.N)), table.Bytes(float64(m.InactiveFile.N)))
	}
	share("file", m.File, split)
	share("shmem", m.Shmem, "")
	share("kernel", m.Kernel, "")
	share("sock", m.Sock, "")
	var limit string
	switch {
	case !m.SwapLimit.OK:
	case m.SwapLimit.N == sample.NoLimit:
		limit = ", no limit"
	default:
		limit = ", limit " + table.Bytes(float64(m.SwapLimit.N))
	}
	bytes("swap", m.Swap, limit)

	var events []table.Span
	event := func(name string, v sample.Value, nonZero table.Style) {
		if !v.OK {
			return
		}
		if len(events) > 0 {
			events = append(events, plain(", "))
		}
		span := plain(fmt.Sprintf("%s %d", name, v.N))
		if v.N > 0 {
			span.Style = nonZero
		}
		events = append(events, span)
	}
	event("low", m.Events.Low, table.Plain)
	event("high", m.Events.High, table.Warn)
	event("max", m.Events.Max, table.Warn)
	event("oom", m.Events.OOM, table.Bad)
	event("oom_kill", m.Events.OOMKill, table.Bad)
	if len(events) > 0 {
		b.row("events", events...)
	}
}

// pressure adds the section on p, without the resources that are unknown;
// none if all are.
func (b *detailBuilder) pressure(p *sample.PSI) {
	if *p == (sample.PSI{}) {
		return
	}
	b.begin("Pressure")
	b.add("legend", detailLine{cell: table.Styled("  % of time some or all tasks were stalled, over 10 s, 60 s, 300 s", table.Dim)})
	for _, r := range []struct {
		label string
		p     *sample.Pressure
	}{{"cpu", &p.CPU}, {"memory", &p.Memory}, {"io", &p.IO}} {
		var spans []table.Span
		stall := func(name string, st sample.Stall) {
			if !st.OK {
				return
			}
			if len(spans) > 0 {
				spans = append(spans, plain("   "))
			}
			spans = append(spans, plain(name))
			for _, v := range []float64{st.Avg10, st.Avg60, st.Avg300} {
				spans = append(spans, table.Span{Text: fmt.Sprintf(" %5.1f%%", v), Style: table.PressureStyle(v)})
			}
		}
		stall("some", r.p.Some)
		stall("full", r.p.Full)
		if len(spans) > 0 {
			b.row(r.label, spans...)
		}
	}
}

func (b *detailBuilder) network(n *docker.Network) {
	b.row("name", plain(n.Name))
	b.row("id", plain(table.ShortID(n.ID)))
	b.row("driver", plain(n.Driver))
	b.row("scope", plain(n.Scope))
	internal := "no"
	if n.Internal {
		internal = "yes"
	}
	b.row("internal", plain(internal))
	for _, sub := range n.Subnets {
		s := sub.CIDR
		if sub.Gateway != "" {
			s += ", gateway " + sub.Gateway
		}
		b.row("subnet", plain(s))
	}
	b.row("created", plain(b.when(n.Created, "unknown")))
	ifname := table.NetworkInterface(n)
	unit := b.totals.Mode.PerSecond()
	if r, ok := b.snap.IfRates[ifname]; ok {
		if rx, tx, ok := b.totals.Traffic(table.IfaceKey(ifname), r); ok {
			b.row("traffic", plain(fmt.Sprintf("rx %s%s, tx %s%s on %s", rx, unit, tx, unit, ifname)))
		}
	}

	b.begin("Containers")
	for _, c := range b.containers() {
		for _, ep := range c.Networks {
			if ep.NetworkID != n.ID {
				continue
			}
			// Rates come first: the rest can be long and is cut at the edge.
			var text string
			if r, ok := b.snap.EndpointRates[c.ID]; ok && b.snap.EndpointRatesFor == n.ID {
				if rx, tx, ok := b.totals.Traffic(table.EndpointKey(n.ID, c.ID), r); ok {
					text = fmt.Sprintf("rx %s%s tx %s%s  ", rx, unit, tx, unit)
				}
				if r.Denied {
					text = "rx ? tx ?  "
				}
			}
			text += endpointText(ep)
			var ports []table.Span
			for _, p := range c.Ports {
				if p.HostPort != 0 {
					ports = append(ports, plain("  "), portSpan(p))
				}
			}
			b.link(docker.KindContainer, c.ID, c.Name, strings.TrimSpace(text), ports...)
		}
	}
	b.end()

	b.labels(n.Labels)
}

func (b *detailBuilder) volume(v *docker.Volume) {
	b.row("name", plain(v.Name))
	b.row("driver", plain(v.Driver))
	b.row("scope", plain(v.Scope))
	b.row("mountpoint", plain(v.Mountpoint))
	size := "not computed yet"
	if v.Size >= 0 {
		size = table.Bytes(float64(v.Size))
	}
	b.row("size", plain(size))
	b.row("created", plain(b.when(v.Created, "unknown")))

	b.begin("Used by")
	for _, c := range b.containers() {
		for _, mount := range c.Mounts {
			if mount.Type == "volume" && mount.Name == v.Name {
				b.link(docker.KindContainer, c.ID, c.Name, mountTarget(mount))
			}
		}
	}
	b.end()

	b.labels(v.Labels)
}

func (b *detailBuilder) image(img *docker.Image) {
	b.row("id", plain(table.ShortID(img.ID)))
	for _, tag := range img.Tags {
		b.row("tag", plain(tag))
	}
	if img.Dangling() {
		b.row("tag", table.Span{Text: "none (dangling)", Style: table.Dim})
	}
	b.row("size", plain(table.Bytes(float64(img.Size))))
	b.row("created", plain(b.when(img.Created, "unknown")))

	var outdated []*docker.Container
	b.begin("Containers")
	for _, c := range b.containers() {
		if c.ImageID == img.ID {
			b.link(docker.KindContainer, c.ID, c.Name, c.State)
		} else if table.Outdated(c, img) {
			outdated = append(outdated, c)
		}
	}
	b.end()

	if len(outdated) > 0 {
		b.begin("Containers of an older image of this tag")
		for _, c := range outdated {
			b.link(docker.KindContainer, c.ID, c.Name, c.State,
				table.Span{Text: "  " + c.Image + " was " + table.ShortID(c.ImageID), Style: table.Warn})
		}
		b.end()
	}
}

func (b *detailBuilder) labels(labels map[string]string) {
	b.begin("Labels")
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		b.text(k, k+"="+labels[k])
	}
	b.end()
}

// containers returns the snapshot's containers sorted by name.
func (b *detailBuilder) containers() []*docker.Container {
	out := make([]*docker.Container, len(b.snap.Entries))
	for i, e := range b.snap.Entries {
		out[i] = e.C
	}
	slices.SortFunc(out, func(a, b *docker.Container) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// when formats a time with its age; unset is the text for a zero time.
func (b *detailBuilder) when(t time.Time, unset string) string {
	// The daemon reports some missing times as the Unix epoch.
	if t.Unix() <= 0 {
		return unset
	}
	return fmt.Sprintf("%s ago (%s)", table.Duration(b.snap.Time.Sub(t)), t.Local().Format("2006-01-02 15:04:05"))
}

func imageName(img *docker.Image) string {
	if img.Dangling() {
		return table.ShortID(img.ID)
	}
	return img.Tags[0]
}

func limits(c *docker.Container) string {
	cpu, mem, pids := "none", "none", "none"
	if c.CPULimit > 0 {
		cpu = strconv.FormatFloat(c.CPULimit, 'f', -1, 64) + " cores"
	}
	if c.MemLimit > 0 {
		mem = table.Bytes(float64(c.MemLimit))
	}
	if c.PidsLimit > 0 {
		pids = strconv.FormatInt(c.PidsLimit, 10)
	}
	return fmt.Sprintf("cpu %s, memory %s, pids %s", cpu, mem, pids)
}

func portText(p docker.Port) string {
	port := fmt.Sprintf("%d/%s", p.ContainerPort, p.Proto)
	if p.HostPort == 0 {
		return port + " (not published)"
	}
	return net.JoinHostPort(p.HostIP, strconv.Itoa(p.HostPort)) + " → " + port
}

// portSpan styles a port by exposure: reachable from other hosts, published
// on loopback only, or not published.
func portSpan(p docker.Port) table.Span {
	style := table.Dim
	switch {
	case p.Reachable():
		style = table.Warn
	case p.HostPort != 0:
		style = table.Plain
	}
	return table.Span{Text: portText(p), Style: style}
}

// mountTarget describes where and how something is mounted.
func mountTarget(m docker.Mount) string {
	if m.RW {
		return m.Destination + "  rw"
	}
	return m.Destination + "  ro"
}

func endpointText(ep docker.Endpoint) string {
	var parts []string
	for _, s := range []string{ep.IPv4, ep.IPv6, ep.MAC} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if len(ep.Aliases) > 0 {
		parts = append(parts, "aliases "+strings.Join(ep.Aliases, ", "))
	}
	return strings.Join(parts, "  ")
}
