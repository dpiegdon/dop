package sample

import (
	"path/filepath"
	"testing"
)

func TestInterfaces(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	dev := filepath.Join(f.proc, "net", "dev")

	if got := s.Interfaces(t0); got != nil {
		t.Fatalf("missing file: got %v", got)
	}
	f.write(dev, netDev(
		"    lo: 500 5 0 0 0 0 0 0 500 5 0 0 0 0 0 0",
		"br-0123456789ab:1000 1 0 0 0 0 0 0 4000 1 0 0 0 0 0 0",
		"docker0: 9000 1 0 0 0 0 0 0 9000 1 0 0 0 0 0 0"))
	first := s.Interfaces(t0)
	if r := first["br-0123456789ab"]; r != (IfRate{NoRates: true, RxBytes: 1000, TxBytes: 4000}) || len(first) != 3 {
		t.Fatalf("first reading has totals and no rates: got %v", first)
	}
	f.write(dev, netDev(
		"    lo: 500 5 0 0 0 0 0 0 500 5 0 0 0 0 0 0",
		"br-0123456789ab:3000 1 0 0 0 0 0 0 5000 1 0 0 0 0 0 0",
		"docker0: 100 1 0 0 0 0 0 0 9500 1 0 0 0 0 0 0",
		"br-new: 7 1 0 0 0 0 0 0 7 1 0 0 0 0 0 0"))
	got := s.Interfaces(at(2000))
	if r := got["br-0123456789ab"]; r != (IfRate{Rx: 1000, Tx: 500, RxBytes: 3000, TxBytes: 5000}) {
		t.Errorf("bridge rate %+v", r)
	}
	if r := got["docker0"]; r != (IfRate{NoRates: true, RxBytes: 100, TxBytes: 9500}) {
		t.Errorf("an interface whose counter went backwards must have totals and no rate: %+v", r)
	}
	if r := got["br-new"]; r != (IfRate{NoRates: true, RxBytes: 7, TxBytes: 7}) {
		t.Errorf("a new interface must have totals and no rate yet: %+v", r)
	}
	if r := got["lo"]; r != (IfRate{RxBytes: 500, TxBytes: 500}) {
		t.Errorf("lo rate %+v", r)
	}
	// A reading right after the last one returns the same rates.
	if again := s.Interfaces(at(2050)); again["br-0123456789ab"] != got["br-0123456789ab"] {
		t.Errorf("quick re-read changed rates: %v", again)
	}
}
