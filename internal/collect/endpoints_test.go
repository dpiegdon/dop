package collect

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/fakedocker"
	"github.com/dpiegdon/dop/internal/sample"
)

// endpointFake is a fakeSource that knows a fixed rate for every endpoint.
type endpointFake struct {
	fakeSource
	calls [][]sample.EndpointTarget
}

func (f *endpointFake) EndpointRates(_ time.Time, targets []sample.EndpointTarget) map[string]sample.IfRate {
	f.calls = append(f.calls, targets)
	out := map[string]sample.IfRate{}
	for _, t := range targets {
		out[t.ID] = sample.IfRate{Rx: 1, Tx: 2}
	}
	return out
}

func networkStore(t *testing.T) *docker.Store {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	d := fakedocker.New()
	go d.Serve(l)
	t.Cleanup(d.Close)

	front := fakedocker.Endpoint{NetworkID: "n1", NetworkName: "front", MAC: "02:00:00:00:00:01"}
	back := fakedocker.Endpoint{NetworkID: "n2", NetworkName: "back", MAC: "02:00:00:00:00:02"}
	d.SetNetwork(fakedocker.Network{ID: "n1", Name: "front", Driver: "bridge"}, "")
	d.SetNetwork(fakedocker.Network{ID: "n2", Name: "back", Driver: "bridge"}, "")
	for _, c := range []fakedocker.Container{
		{ID: "both", State: "running", Pid: 1, Networks: []fakedocker.Endpoint{front, back}},
		{ID: "front", State: "running", Pid: 2, Networks: []fakedocker.Endpoint{front}},
		{ID: "back", State: "running", Pid: 3, Networks: []fakedocker.Endpoint{back}},
		{ID: "stopped", State: "exited", Networks: []fakedocker.Endpoint{front}},
		{ID: "host", State: "running", Pid: 4, NetworkMode: "host", Networks: []fakedocker.Endpoint{front}},
	} {
		c.Name = c.ID
		d.Set(c, "")
	}

	client, err := docker.NewClient("unix://" + sock)
	if err != nil {
		t.Fatal(err)
	}
	store := docker.NewStore(client)
	if err := store.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestNetworkFocus(t *testing.T) {
	src := &endpointFake{fakeSource: fakeSource{ok: true}}
	c := New(networkStore(t), src)

	if snap := c.Snapshot(time.Now()); snap.EndpointRatesFor != "" || snap.EndpointRates != nil {
		t.Errorf("rates without a focus: %q %v", snap.EndpointRatesFor, snap.EndpointRates)
	}

	c.SetNetworkFocus("n1")
	select {
	case <-c.kick:
	default:
		t.Error("setting the focus should trigger a snapshot")
	}
	snap := c.Snapshot(time.Now())
	got := src.calls[len(src.calls)-1]
	slices.SortFunc(got, func(a, b sample.EndpointTarget) int { return a.Pid - b.Pid })
	want := []sample.EndpointTarget{
		{ID: "both", Pid: 1, MAC: "02:00:00:00:00:01"},
		{ID: "front", Pid: 2, MAC: "02:00:00:00:00:01", Only: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("targets %+v, want %+v", got, want)
	}
	if snap.EndpointRatesFor != "n1" || len(snap.EndpointRates) != 2 || snap.EndpointRates["both"].Tx != 2 {
		t.Errorf("snapshot has %q %v", snap.EndpointRatesFor, snap.EndpointRates)
	}

	c.SetNetworkFocus("")
	snap = c.Snapshot(time.Now())
	if snap.EndpointRatesFor != "" || snap.EndpointRates != nil {
		t.Errorf("rates after clearing the focus: %q %v", snap.EndpointRatesFor, snap.EndpointRates)
	}
	if last := src.calls[len(src.calls)-1]; len(last) != 0 {
		t.Errorf("targets after clearing the focus: %+v", last)
	}
}

func TestNetworkFocusUnsupportedSource(t *testing.T) {
	c := New(networkStore(t), &fakeSource{ok: true})
	c.SetNetworkFocus("n1")
	if snap := c.Snapshot(time.Now()); snap.EndpointRatesFor != "" || snap.EndpointRates != nil {
		t.Errorf("got %q %v", snap.EndpointRatesFor, snap.EndpointRates)
	}
}

func TestAutoForwardsEndpointRates(t *testing.T) {
	targets := []sample.EndpointTarget{{ID: "a", Pid: 1}}
	primary := &endpointFake{}
	a := &Auto{Primary: primary, Fallback: &fakeSource{ok: true}}
	if got := a.EndpointRates(time.Time{}, targets); got["a"].Rx != 1 {
		t.Errorf("got %v from the primary", got)
	}
	for i := range autoMisses {
		a.Sample(time.Unix(int64(i), 0), []sample.Target{{ID: "a"}})
	}
	if got := a.EndpointRates(time.Time{}, targets); got != nil || len(primary.calls) != 1 {
		t.Errorf("got %v after the switch, %d calls", got, len(primary.calls))
	}
	a = &Auto{Primary: &fakeSource{}, Fallback: &fakeSource{}}
	if got := a.EndpointRates(time.Time{}, targets); got != nil {
		t.Errorf("got %v from a source without them", got)
	}
}
