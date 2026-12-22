// Command dopfake simulates a small Docker host for developing dop where
// Docker cannot run. It serves a fake Docker API on a unix socket and keeps
// fake cgroup v2 and /proc trees up to date, then prints the dop command line
// that uses them.
//
// Usage:
//
//	dopfake DIR
package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/dpiegdon/dop/internal/fakedocker"
)

const tick = 250 * time.Millisecond

func main() {
	log.SetFlags(0)
	log.SetPrefix("dopfake: ")
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: dopfake DIR")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		log.Fatal(err)
	}
}

func run(dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	// Files in DIR are replaced: refuse a directory that is not dopfake's.
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		switch e.Name() {
		case "cgroup", "proc", "docker.sock":
		default:
			return fmt.Errorf("%s: not empty and not a dopfake directory (found %s)", dir, e.Name())
		}
	}
	t := tree{cgroup: filepath.Join(dir, "cgroup"), proc: filepath.Join(dir, "proc")}
	for _, d := range []string{t.cgroup, t.proc} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}

	sock := filepath.Join(dir, "docker.sock")
	if err := os.Remove(sock); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	defer os.Remove(sock)

	d := fakedocker.New()
	s := newSim(d, time.Now())
	s.step(time.Now())
	if err := t.writeAll(s); err != nil {
		l.Close()
		return err
	}

	served := make(chan error, 1)
	go func() { served <- d.Serve(l) }()
	defer d.Close()

	fmt.Printf("dop --host unix://%s --cgroup-root %s --proc-root %s\n", sock, t.cgroup, t.proc)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-sig:
			return nil
		case err := <-served:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case now := <-ticker.C:
			for _, st := range s.step(now) {
				if err := t.remove(st); err != nil {
					return err
				}
			}
			if err := t.writeAll(s); err != nil {
				return err
			}
		}
	}
}
