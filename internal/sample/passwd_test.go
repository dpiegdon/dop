package sample

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestParsePasswd(t *testing.T) {
	for _, tt := range []struct {
		name, in string
		want     map[int]string
	}{
		{"empty", "", map[int]string{}},
		{"normal", "root:x:0:0:root:/root:/bin/sh\napp:x:1000:1000::/:\n", map[int]string{0: "root", 1000: "app"}},
		{"no final newline", "app:x:7:7::/:", map[int]string{7: "app"}},
		{"duplicate UID", "root:x:0:0::/:\ntoor:x:0:0::/:\n", map[int]string{0: "root"}},
		{"malformed", "\n# comment\nnouid\na:x\nb:x:\nc:x::1\nd:x:-1:1\ne:x:1z:1\n:x:5:5\ng:x:99999999999:1\nok:x:3:3\n",
			map[int]string{3: "ok"}},
		{"cut off in the UID", "a:x:1:1\nb:x:10", map[int]string{1: "a"}},
	} {
		if got := parsePasswd([]byte(tt.in)); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestReadContained(t *testing.T) {
	f := newFakeTree(t)
	dir := t.TempDir()
	readPasswd := func(dir string) ([]byte, error) { return readContained(dir, "etc/passwd", maxPasswd) }
	path := filepath.Join(dir, "etc/passwd")
	fails := func(what string) {
		t.Helper()
		if data, err := readPasswd(dir); err == nil {
			t.Errorf("%s: read %q", what, data)
		}
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}

	f.write(path, strings.Repeat("x", maxPasswd+10))
	if data, err := readPasswd(dir); err != nil || len(data) != maxPasswd {
		t.Errorf("large file: %d bytes, %v", len(data), err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	fails("missing")

	outside := filepath.Join(t.TempDir(), "passwd")
	f.write(outside, "host:x:0:0\n")
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	fails("symlink out of the container")

	if err := os.Symlink("../../../../../../etc/passwd", path); err != nil {
		t.Fatal(err)
	}
	fails("relative symlink out of the container")

	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Fatal(err)
	}
	fails("FIFO")

	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	fails("directory")

	// Symlinks inside the container are followed as the container sees them.
	f.write(filepath.Join(dir, "etc/static/passwd"), "app:x:7:7\n")
	if err := os.Symlink("/etc/alias", path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("static/passwd", filepath.Join(dir, "etc/alias")); err != nil {
		t.Fatal(err)
	}
	if data, err := readPasswd(dir); err != nil || string(data) != "app:x:7:7\n" {
		t.Errorf("symlinks inside: %q, %v", data, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("passwd", path); err != nil {
		t.Fatal(err)
	}
	fails("symlink loop")
}

func TestProcessUser(t *testing.T) {
	const passwd = "root/etc/passwd"
	f := newFakeTree(t)
	s := f.sampler()
	// Process 100 is in both containers, so only the target selects the file.
	f.pids(procsRel, 100)
	f.pids("docker/"+id2, 100)
	f.stat(100, fakeProc{})
	f.procFile(100, "status", "Uid:\t0\t33\t0\t0\n")
	check := func(what string, sec int, id string, pid int, want string) {
		t.Helper()
		ps := listProcs(t, s, t0.Add(time.Duration(sec)*time.Second), Target{ID: id, Pid: pid})
		if len(ps) != 1 || ps[0].User != want || ps[0].UID != 33 {
			t.Errorf("%s: got %+v, want user %q", what, ps, want)
		}
	}

	check("missing", 0, id1, 100, "")
	f.procFile(100, passwd, "www:x:33:33::/:\n")
	check("back-off", 59, id1, 100, "")
	check("retry", 60, id1, 100, "www")
	f.procFile(100, passwd, "web:x:33:33::/:\n")
	check("cached", 119, id1, 100, "www")
	check("read again", 120, id1, 100, "web")

	f.procFile(200, passwd, "other:x:33:33::/:\n")
	check("new init process", 121, id1, 200, "other")
	f.procFile(100, passwd, "second:x:33:33::/:\n")
	check("other container", 122, id2, 100, "second")
	f.procFile(100, passwd, "app:x:1000:1000::/:\n")
	check("UID not listed", 182, id2, 100, "")
	f.procFile(100, passwd, "back:x:33:33::/:\n")
	check("listed again", 242, id2, 100, "back")
	if err := os.Remove(filepath.Join(f.proc, "100", passwd)); err != nil {
		t.Fatal(err)
	}
	check("removed", 302, id2, 100, "")
}
