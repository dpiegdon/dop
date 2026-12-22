package sample

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
)

const mac0, mac1 = "02:42:ac:12:00:02", "02:42:ac:13:00:02"

// address writes the MAC of an interface as seen in the container of pid.
func (f *fakeTree) address(pid int, iface, mac string) {
	f.procFile(pid, "root/sys/class/net/"+iface+"/address", mac+"\n")
}

// wantEndpoints compares the rates in got with want; entries without rates
// and the totals are not compared.
func wantEndpoints(t *testing.T, step string, got, want map[string]IfRate) {
	t.Helper()
	got = maps.Clone(got)
	for id, r := range got {
		if r.NoRates && !r.Denied {
			delete(got, id)
			continue
		}
		r.RxBytes, r.TxBytes = 0, 0
		got[id] = r
	}
	if !maps.Equal(got, want) {
		t.Errorf("%s: got %v, want %v", step, got, want)
	}
}

func TestEndpointOnlyNetwork(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	tg := []EndpointTarget{{ID: id1, Pid: 10, Only: true}, {ID: id2, Pid: 11, Only: true}} // 11 does not exist
	f.procFile(10, "net/dev", netDev(netLine("lo", 5, 5), netLine("eth0", 100, 200), netLine("eth1", 10, 20)))
	wantEndpoints(t, "first reading", s.EndpointRates(at(0), tg), nil)
	f.procFile(10, "net/dev", netDev(netLine("lo", 9000, 9000), netLine("eth0", 1100, 400), netLine("eth1", 1010, 220)))
	want := map[string]IfRate{id1: {Rx: 1000, Tx: 200}}
	wantEndpoints(t, "second reading", s.EndpointRates(at(2000), tg), want)
}

func TestEndpointByMAC(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	f.address(10, "eth0", mac0)
	f.address(10, "eth1", mac1)
	tg := []EndpointTarget{{ID: id1, Pid: 10, MAC: "02:42:AC:13:00:02"}}
	f.procFile(10, "net/dev", netDev(netLine("eth0", 0, 0), netLine("eth1", 100, 100)))
	wantEndpoints(t, "first reading", s.EndpointRates(at(0), tg), nil)
	f.procFile(10, "net/dev", netDev(netLine("eth0", 7000, 7000), netLine("eth1", 600, 1100)))
	wantEndpoints(t, "second reading", s.EndpointRates(at(1000), tg), map[string]IfRate{id1: {Rx: 500, Tx: 1000}})

	// The container's other network has a baseline of its own.
	tg[0].MAC = mac0
	wantEndpoints(t, "other network", s.EndpointRates(at(1010), tg), nil)
	f.procFile(10, "net/dev", netDev(netLine("eth0", 7100, 7200), netLine("eth1", 600, 1100)))
	wantEndpoints(t, "other network again", s.EndpointRates(at(2010), tg), map[string]IfRate{id1: {Rx: 100, Tx: 200}})
}

func TestEndpointUnmatched(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	f.address(11, "eth0", mac0)
	// The address of 10 is unreadable, whoever runs the test.
	if err := os.MkdirAll(filepath.Join(f.proc, "10/root/sys/class/net/eth0/address"), 0o755); err != nil {
		t.Fatal(err)
	}
	tg := []EndpointTarget{{ID: id1, Pid: 10, MAC: mac0}, {ID: id2, Pid: 11, MAC: mac1}, {ID: "no-mac", Pid: 11}, {ID: "no-pid", MAC: mac0}}
	for i := range 3 {
		for _, pid := range []int{10, 11} {
			f.procFile(pid, "net/dev", netDev(netLine("eth0", uint64(i*100), 0)))
		}
		wantEndpoints(t, "unmatched", s.EndpointRates(at(i*1000), tg), nil)
	}
}

func TestEndpointCounterReset(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	f.address(10, "eth0", mac0)
	f.procFile(11, "net/dev", netDev())
	tg := []EndpointTarget{{ID: id1, Pid: 10, MAC: mac0}, {ID: id2, Pid: 11, Only: true}}
	set := func(rx, tx uint64) {
		for _, pid := range []int{10, 11} {
			f.procFile(pid, "net/dev", netDev(netLine("eth0", rx, tx)))
		}
	}
	both := func(rx, tx float64) map[string]IfRate {
		return map[string]IfRate{id1: {Rx: rx, Tx: tx}, id2: {Rx: rx, Tx: tx}}
	}
	set(1000, 1000)
	s.EndpointRates(at(0), tg)
	set(2000, 1000)
	wantEndpoints(t, "before reset", s.EndpointRates(at(1000), tg), both(1000, 0))
	set(3000, 10)
	wantEndpoints(t, "reset", s.EndpointRates(at(2000), tg), nil)
	set(3100, 60)
	wantEndpoints(t, "after reset", s.EndpointRates(at(3000), tg), both(100, 50))
}

func TestEndpointQuickResample(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	tg := []EndpointTarget{{ID: id1, Pid: 10, Only: true}}
	set := func(rx uint64) { f.procFile(10, "net/dev", netDev(netLine("eth0", rx, 0))) }
	set(0)
	s.EndpointRates(at(0), tg)
	set(50)
	wantEndpoints(t, "too early for a first rate", s.EndpointRates(at(50), tg), nil)
	set(1000)
	want := map[string]IfRate{id1: {Rx: 1000}}
	wantEndpoints(t, "from the first baseline", s.EndpointRates(at(1000), tg), want)
	set(9000)
	wantEndpoints(t, "quick", s.EndpointRates(at(1099), tg), want)
	wantEndpoints(t, "after quick", s.EndpointRates(at(2000), tg), map[string]IfRate{id1: {Rx: 8000}})
}

func TestEndpointStateDropped(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	f.procFile(10, "net/dev", netDev(netLine("eth0", 1, 1)))
	f.procFile(11, "net/dev", netDev(netLine("eth0", 1, 1)))
	a, b := EndpointTarget{ID: id1, Pid: 10, Only: true}, EndpointTarget{ID: id2, Pid: 11, Only: true}
	s.EndpointRates(at(0), []EndpointTarget{a, b})
	s.EndpointRates(at(1000), []EndpointTarget{a})
	wantEndpoints(t, "b returns", s.EndpointRates(at(2000), []EndpointTarget{a, b}), map[string]IfRate{id1: {}})
	s.EndpointRates(at(3000), nil)
	if len(s.endpoints) != 0 {
		t.Errorf("%d states left", len(s.endpoints))
	}
	wantEndpoints(t, "all return", s.EndpointRates(at(4000), []EndpointTarget{a, b}), nil)
}

func TestEndpointMappingCache(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	tg := EndpointTarget{ID: id1, Pid: 10, MAC: mac0}
	rates := func(ms int) map[string]IfRate { return s.EndpointRates(at(ms), []EndpointTarget{tg}) }
	f.address(10, "eth0", mac0)
	f.procFile(10, "net/dev", netDev(netLine("eth0", 0, 0)))
	rates(0)
	if err := os.RemoveAll(filepath.Join(f.proc, "10", "root")); err != nil {
		t.Fatal(err)
	}
	f.procFile(10, "net/dev", netDev(netLine("eth0", 100, 0)))
	wantEndpoints(t, "cached", rates(1000), map[string]IfRate{id1: {Rx: 100}})

	// After a restart the network is on another interface.
	tg.Pid = 20
	f.address(20, "eth0", mac1)
	f.address(20, "eth1", mac0)
	f.procFile(20, "net/dev", netDev(netLine("eth0", 5000, 0), netLine("eth1", 200, 0)))
	wantEndpoints(t, "new pid", rates(2000), nil)
	f.procFile(20, "net/dev", netDev(netLine("eth0", 9000, 0), netLine("eth1", 230, 0)))
	wantEndpoints(t, "new pid again", rates(3000), map[string]IfRate{id1: {Rx: 30}})

	// The interface is replaced while the container runs.
	f.address(20, "eth2", mac0)
	f.procFile(20, "net/dev", netDev(netLine("eth0", 9000, 0), netLine("eth2", 4000, 0)))
	wantEndpoints(t, "replaced", rates(4000), nil)
	f.procFile(20, "net/dev", netDev(netLine("eth0", 9000, 0), netLine("eth2", 4007, 0)))
	wantEndpoints(t, "replaced again", rates(5000), map[string]IfRate{id1: {Rx: 7}})
}

func TestEndpointTotals(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	f.address(10, "eth1", mac1)
	tg := []EndpointTarget{{ID: id1, Pid: 10, Only: true}, {ID: id2, Pid: 10, MAC: mac1}}
	f.procFile(10, "net/dev", netDev(netLine("lo", 5, 5), netLine("eth0", 100, 200), netLine("eth1", 10, 20)))
	got := s.EndpointRates(at(0), tg)
	want := map[string]IfRate{
		id1: {NoRates: true, RxBytes: 110, TxBytes: 220},
		id2: {NoRates: true, RxBytes: 10, TxBytes: 20},
	}
	if !maps.Equal(got, want) {
		t.Errorf("first reading: got %v, want %v", got, want)
	}
	f.procFile(10, "net/dev", netDev(netLine("eth0", 100, 200), netLine("eth1", 1010, 20)))
	got = s.EndpointRates(at(1000), tg)
	want = map[string]IfRate{
		id1: {Rx: 1000, RxBytes: 1110, TxBytes: 220},
		id2: {Rx: 1000, RxBytes: 1010, TxBytes: 20},
	}
	if !maps.Equal(got, want) {
		t.Errorf("second reading: got %v, want %v", got, want)
	}
}
