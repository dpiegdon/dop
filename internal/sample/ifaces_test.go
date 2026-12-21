package sample

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeNetDev(t *testing.T, root string, lines string) {
	t.Helper()
	dir := filepath.Join(root, "net")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	head := "Inter-|   Receive                                                |  Transmit\n" +
		" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n"
	if err := os.WriteFile(filepath.Join(dir, "dev"), []byte(head+lines), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInterfaces(t *testing.T) {
	root := t.TempDir()
	s := New(Config{ProcRoot: root, CgroupRoot: root})
	t0 := time.Unix(1000, 0)

	if got := s.Interfaces(t0); got != nil {
		t.Fatalf("missing file: got %v", got)
	}
	writeNetDev(t, root,
		"    lo: 500 5 0 0 0 0 0 0 500 5 0 0 0 0 0 0\n"+
			"br-0123456789ab:1000 1 0 0 0 0 0 0 4000 1 0 0 0 0 0 0\n"+
			"docker0: 9000 1 0 0 0 0 0 0 9000 1 0 0 0 0 0 0\n")
	if got := s.Interfaces(t0); len(got) != 0 {
		t.Fatalf("first reading has no rates: got %v", got)
	}
	writeNetDev(t, root,
		"    lo: 500 5 0 0 0 0 0 0 500 5 0 0 0 0 0 0\n"+
			"br-0123456789ab:3000 1 0 0 0 0 0 0 5000 1 0 0 0 0 0 0\n"+
			"docker0: 100 1 0 0 0 0 0 0 9500 1 0 0 0 0 0 0\n"+
			"br-new: 7 1 0 0 0 0 0 0 7 1 0 0 0 0 0 0\n")
	got := s.Interfaces(t0.Add(2 * time.Second))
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
	if again := s.Interfaces(t0.Add(2*time.Second + 50*time.Millisecond)); again["br-0123456789ab"] != got["br-0123456789ab"] {
		t.Errorf("quick re-read changed rates: %v", again)
	}
}
