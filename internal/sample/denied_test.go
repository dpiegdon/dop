package sample

import (
	"os"
	"path/filepath"
	"testing"
)

// deny makes path unreadable; the test is skipped where that has no effect.
func deny(t *testing.T, path string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o755) })
}

func TestDeniedReads(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	rel := "docker/" + id1
	f.basic(rel)
	f.setPidCgroup(100, "/"+rel)
	f.pids(rel, 100)
	f.stat(100, fakeProc{})
	f.io(100, 1, 1)
	f.procFile(100, "net/dev", netDev(netLine("eth0", 1, 1)))
	f.procFile(100, "root/etc/passwd", "root:x:0:0::/:/bin/sh\n")
	target := Target{ID: id1, Pid: 100}
	only := []EndpointTarget{{ID: id1, Pid: 100, Only: true}}

	_, ms := s.Sample(at(0), []Target{target})
	procs, _ := s.Processes(at(0), target)
	if m := ms[id1]; !m.OK || !m.NetOK || m.NetDenied || len(procs) != 1 || procs[0].IODenied || procs[0].UserDenied {
		t.Fatalf("readable tree: %+v %+v", m, procs)
	}

	// A missing file is not a lack of permission.
	gone := Target{ID: id2, Pid: 200}
	f.basic("docker/" + id2)
	f.setPidCgroup(200, "/docker/"+id2)
	if _, ms := s.Sample(at(0), []Target{gone}); ms[id2].NetOK || ms[id2].NetDenied {
		t.Errorf("missing net/dev: %+v", ms[id2])
	}

	proc := filepath.Join(f.proc, "100")
	deny(t, filepath.Join(proc, "net"))
	deny(t, filepath.Join(proc, "io"))
	deny(t, filepath.Join(proc, "root"))
	s = f.sampler()
	_, ms = s.Sample(at(1000), []Target{target})
	if m := ms[id1]; !m.OK || m.NetOK || !m.NetDenied {
		t.Errorf("unreadable net/dev: %+v", m)
	}
	procs, ok := s.Processes(at(1000), target)
	if !ok || len(procs) != 1 || !procs[0].IODenied || !procs[0].UserDenied || procs[0].IOOK || procs[0].User != "" {
		t.Errorf("unreadable io and root: %+v", procs)
	}
	if r := s.EndpointRates(at(1000), only); !r[id1].Denied {
		t.Errorf("unreadable endpoint counters: %+v", r)
	}
}
