package collect

import (
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/sample"
)

type fakeSource struct {
	ok    bool
	calls int
}

func (f *fakeSource) Sample(_ time.Time, targets []sample.Target) (sample.Host, map[string]sample.Metrics) {
	f.calls++
	out := map[string]sample.Metrics{}
	for _, t := range targets {
		out[t.ID] = sample.Metrics{OK: f.ok}
	}
	return sample.Host{}, out
}

func (f *fakeSource) Processes(time.Time, sample.Target) ([]sample.Process, bool) { return nil, f.ok }

func TestAutoFallsBackWhenPrimarySeesNothing(t *testing.T) {
	primary, fallback := &fakeSource{}, &fakeSource{ok: true}
	a := &Auto{Primary: primary, Fallback: fallback}
	one := []sample.Target{{ID: "a"}}

	a.Sample(time.Time{}, nil) // nothing running proves nothing
	start := time.Unix(100, 0)
	if _, m := a.Sample(start, one); m["a"].OK || a.Fallen() {
		t.Fatal("a single empty sample must not switch yet")
	}
	if a.Sample(start.Add(10*time.Millisecond), one); a.Fallen() {
		t.Fatal("empty samples in quick succession must not switch")
	}
	if _, m := a.Sample(start.Add(autoGrace), one); !m["a"].OK || !a.Fallen() {
		t.Fatal("an empty sample after the grace period must switch to the fallback")
	}
	before := primary.calls
	a.Sample(time.Time{}, one)
	if primary.calls != before {
		t.Error("the primary must not be asked again after the switch")
	}
	if _, ok := a.Processes(time.Time{}, one[0]); !ok {
		t.Error("processes must come from the fallback after the switch")
	}
}

func TestAutoStaysOnProvenPrimary(t *testing.T) {
	primary, fallback := &fakeSource{ok: true}, &fakeSource{ok: true}
	a := &Auto{Primary: primary, Fallback: fallback}
	one := []sample.Target{{ID: "a"}}
	a.Sample(time.Time{}, one)
	primary.ok = false // e.g. every container restarting at once
	for range 5 {
		a.Sample(time.Time{}, one)
	}
	if a.Fallen() || fallback.calls != 0 {
		t.Error("a primary that has worked once must be kept")
	}
}
