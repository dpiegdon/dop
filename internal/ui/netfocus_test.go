package ui

import (
	"slices"
	"testing"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
)

func TestNetworkDetailShowsContainerTraffic(t *testing.T) {
	m := openDetail(Deps{}, docker.KindNetwork, frontID)
	rejectView(t, m, "rx 3.0K/s")

	snap := resourceSnapshot()
	snap.EndpointRates = map[string]sample.IfRate{webID: {Rx: 3 << 10, Tx: 50}}
	snap.EndpointRatesFor = "bbbb"
	m = send(m, snap)
	rejectView(t, m, "rx 3.0K/s")

	snap.EndpointRatesFor = frontID
	m = send(m, snap)
	// Rates lead the line; only the container with an entry has them.
	wantView(t, m, "rx 3.0K/s tx 50/s  10.0.0.2", "0.0.0.0:8080 → 80/tcp", "10.0.0.3")
	rejectView(t, m, "rx 3.0K/s tx 50/s  10.0.0.3")
}

func TestNetworkFocusFollowsScreens(t *testing.T) {
	var calls []string
	m := openResources(Deps{SetNetworkFocus: func(id string) { calls = append(calls, id) }}, 140)
	want := func(when string, ids ...string) {
		t.Helper()
		if !slices.Equal(calls, ids) {
			t.Errorf("%s: calls %q, want %q", when, calls, ids)
		}
		calls = nil
	}
	want("list")
	m.push(newDetail(docker.KindNetwork, frontID))
	want("open", frontID)
	m = send(m, resourceSnapshot())
	want("new data")

	m = send(moveTo(t, m, docker.KindContainer, webID), key("enter"))
	want("container on top", "")
	m = send(moveTo(t, m, docker.KindNetwork, frontID), key("enter"))
	want("network on top of that", frontID)
	m = send(m, key("esc"))
	want("back to the container", "")
	m = send(m, key("esc"))
	want("back to the network", frontID)
	m = send(m, key("esc"))
	want("closed", "")

	m.push(newDetail(docker.KindNetwork, frontID))
	m = send(m, key("1"))
	want("left for a list", frontID, "")

	m.push(newDetail(docker.KindNetwork, frontID))
	m.push(newDetail(docker.KindContainer, webID))
	calls = nil
	m = send(m, key("1"))
	// The network detail below is closed without getting the focus back.
	if m.networkFocus != "" || len(calls) != 0 {
		t.Errorf("left a stack for a list: focus %q, calls %q", m.networkFocus, calls)
	}
}
