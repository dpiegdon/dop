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
	if got := s.Interfaces(t0); len(got) != 0 {
		t.Fatalf("first reading has no rates: got %v", got)
	}
	f.write(dev, netDev(
		"    lo: 500 5 0 0 0 0 0 0 500 5 0 0 0 0 0 0",
		"br-0123456789ab:3000 1 0 0 0 0 0 0 5000 1 0 0 0 0 0 0",
		"docker0: 100 1 0 0 0 0 0 0 9500 1 0 0 0 0 0 0",
		"br-new: 7 1 0 0 0 0 0 0 7 1 0 0 0 0 0 0"))
	got := s.Interfaces(at(2000))
	if r := got["br-0123456789ab"]; r != (IfRate{Rx: 1000, Tx: 500}) {
		t.Errorf("bridge rate %+v", r)
	}
	if _, ok := got["docker0"]; ok {
		t.Error("an interface whose counter went backwards must have no rate")
	}
	if _, ok := got["br-new"]; ok {
		t.Error("a new interface must have no rate yet")
	}
	if r := got["lo"]; r != (IfRate{}) {
		t.Errorf("lo rate %+v", r)
	}
	// A reading right after the last one returns the same rates.
	if again := s.Interfaces(at(2050)); again["br-0123456789ab"] != got["br-0123456789ab"] {
		t.Errorf("quick re-read changed rates: %v", again)
	}
}
