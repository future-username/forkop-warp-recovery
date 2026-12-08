// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"testing"
	"time"
)

type memoryStore struct {
	values map[string]series
	fail   bool
}

func (s *memoryStore) Save(section string, value series) error {
	if s.fail {
		return errors.New("disk full")
	}
	s.values[section] = value
	return nil
}

type fakeRouter struct {
	tunnels           []tunnel
	health            map[string]probe
	calls             []string
	applyCalls        int
	store             *memoryStore
	successAt         int
	generateReason    string
	retry             int
	conflict          bool
	rollbackConflict  bool
	cancelAfterChange context.CancelFunc
}

func value(s string) *string { return &s }
func original() fields       { return fields{"key": value("old")} }
func candidate() fields      { return fields{"key": value("candidate")} }

func (r *fakeRouter) List(context.Context) ([]tunnel, error) {
	return append([]tunnel(nil), r.tunnels...), nil
}

func (r *fakeRouter) Probe(_ context.Context, t tunnel) probe {
	if r.successAt > 0 && len(r.calls) >= r.successAt {
		for _, item := range r.tunnels {
			if item.ID == t.ID && equalFields(item.Fields, candidate()) {
				return probe{State: "healthy", Millis: 65}
			}
		}
	}
	if health, ok := r.health[t.ID]; ok {
		return health
	}
	return probe{State: "failed"}
}

func (r *fakeRouter) Generate(_ context.Context, t tunnel) (fields, string, int) {
	s := r.store.values[t.Section]
	if s.Pending == nil || s.Pending.ID != t.ID || s.Attempts < 1 || s.Attempts > limit {
		panic("generator called without durable reservation")
	}
	r.calls = append(r.calls, t.ID)
	if r.generateReason != "" {
		return nil, r.generateReason, r.retry
	}
	return candidate(), "", 0
}

func (r *fakeRouter) Change(_ context.Context, t tunnel, version string, from, to fields) error {
	for i := range r.tunnels {
		item := &r.tunnels[i]
		if item.ID != t.ID || item.Section != t.Section {
			continue
		}
		if version != "" && r.conflict || version == "" && r.rollbackConflict {
			item.Fields = fields{"key": value("manual")}
			return errConflict
		}
		if !equalFields(item.Fields, from) {
			return errConflict
		}
		item.Fields = maps.Clone(to)
		if version != "" && r.cancelAfterChange != nil {
			r.cancelAfterChange()
			return errors.New("power interrupted")
		}
		return nil
	}
	return errConflict
}

func (r *fakeRouter) Apply(ctx context.Context, _ tunnel) error {
	r.applyCalls++
	return ctx.Err()
}

type fixture struct {
	e   *engine
	r   *fakeRouter
	s   *memoryStore
	now time.Time
}

func setup(ids ...string) *fixture {
	s := &memoryStore{values: map[string]series{}}
	r := &fakeRouter{health: map[string]probe{}, store: s}
	for _, id := range ids {
		r.tunnels = append(r.tunnels, tunnel{ID: id, Section: "section", Version: "v1", Enabled: true, Fields: original()})
	}
	f := &fixture{r: r, s: s, now: time.Unix(1000, 0)}
	f.restart()
	return f
}

func (f *fixture) restart() {
	f.e = newEngine(f.r, f.s)
	f.e.series = maps.Clone(f.s.values)
	f.e.now = func() time.Time { return f.now }
	f.e.wait = func(ctx context.Context, d time.Duration) bool {
		f.now = f.now.Add(d)
		return ctx.Err() == nil
	}
}

func (f *fixture) cycles(n int) {
	for i := 0; i < n; i++ {
		f.e.cycle(context.Background(), false)
		f.now = f.now.Add(5 * time.Minute)
	}
}

func TestHealthyAndUncertainProbes(t *testing.T) {
	f := setup("warp")
	for _, p := range []probe{
		{State: "healthy", Millis: 65}, {State: "unknown", Reason: "no_binding"},
		{State: "waiting", Reason: "wan_or_dns"}, {State: "waiting", Reason: "cascade"},
		{State: "waiting", Reason: "test_site"}, {State: "waiting", Reason: "registration_route"},
	} {
		f.r.health["warp"] = p
		f.cycles(4)
	}
	if len(f.r.calls) != 0 || len(f.s.values) != 0 {
		t.Fatal("uncertain or healthy probes consumed an attempt")
	}
}

func TestSuccessAtOneThreeFive(t *testing.T) {
	for _, n := range []int{1, 3, 5} {
		f := setup("warp")
		f.r.successAt = n
		f.cycles(16)
		s := f.s.values["section"]
		if len(f.r.calls) != n || s.Attempts != 0 || s.ResolvedAttempts != n || s.Pending != nil ||
			!equalFields(f.r.tunnels[0].Fields, candidate()) {
			t.Fatalf("success at %d: calls %v, series %+v", n, f.r.calls, s)
		}
	}
}

func TestLimitRestartAndIndependentOutage(t *testing.T) {
	f := setup("warp")
	f.cycles(6)
	if len(f.r.calls) != 4 {
		t.Fatal(f.r.calls)
	}
	f.restart()
	f.cycles(100)
	if len(f.r.calls) != 5 {
		t.Fatal(f.r.calls)
	}
	f.restart()
	f.cycles(288)
	if st := f.e.last["warp"]; st.State != "exhausted" || st.Attempts != 5 || len(f.r.calls) != 5 {
		t.Fatal(st, f.r.calls)
	}
	f.r.health["warp"] = probe{State: "healthy"}
	f.cycles(1)
	if f.s.values["section"].Attempts != 5 {
		t.Fatal("one success reset the limit")
	}
	delete(f.r.health, "warp")
	f.cycles(3)
	if len(f.r.calls) != 5 {
		t.Fatal("flapping restarted recovery")
	}
	f.r.health["warp"] = probe{State: "healthy"}
	f.cycles(2)
	if f.s.values["section"].Attempts != 0 {
		t.Fatal("two successes did not close the series")
	}
	delete(f.r.health, "warp")
	f.cycles(3)
	if len(f.r.calls) != 6 || f.s.values["section"].Attempts != 1 {
		t.Fatal("new outage did not start at one")
	}
}

func TestSectionQueueAndIndependentBudgets(t *testing.T) {
	f := setup("a", "b", "c")
	f.r.tunnels[2].Section = "other"
	f.cycles(15)
	var first []string
	second := 0
	for _, id := range f.r.calls {
		if id == "c" {
			second++
		} else {
			first = append(first, id)
		}
	}
	if !reflect.DeepEqual(first, []string{"a", "b", "a", "b", "a"}) || second != 5 {
		t.Fatal(f.r.calls)
	}
	f.r.health["a"] = probe{State: "healthy"}
	f.cycles(3)
	if f.s.values["section"].Attempts != 5 {
		t.Fatal("one healthy tunnel closed the series")
	}
	f.r.tunnels[1].Enabled = false
	f.cycles(5)
	if f.s.values["section"].Attempts != 5 {
		t.Fatal("membership change closed the series")
	}
	f.r.tunnels[1].Enabled = true
	f.cycles(3)
	if len(f.r.calls) != 10 {
		t.Fatal("toggle changed the budget")
	}
}

func TestManualChecksAndDiskFailure(t *testing.T) {
	f := setup("warp")
	for i := 0; i < 10; i++ {
		f.e.cycle(context.Background(), true)
	}
	if len(f.r.calls) != 0 || len(f.s.values) != 0 {
		t.Fatal("manual checks modified persistent state")
	}
	f.s.fail = true
	f.cycles(7)
	if len(f.r.calls) != 0 || f.e.last["warp"].Reason != "journal" {
		t.Fatal(f.e.last["warp"])
	}
}

func TestResumeAfterInterruption(t *testing.T) {
	t.Run("reserved", func(t *testing.T) {
		f := setup("warp")
		f.s.values["section"] = series{Began: f.now, Attempts: 4, Pending: &operation{ID: "warp", Version: "v1", Before: original()}}
		f.restart()
		f.cycles(1)
		s := f.s.values["section"]
		if s.Attempts != 4 || s.Pending != nil || len(f.r.calls) != 0 {
			t.Fatal(s)
		}
	})
	for _, success := range []bool{false, true} {
		f := setup("warp")
		ctx, cancel := context.WithCancel(context.Background())
		f.r.cancelAfterChange = cancel
		f.cycles(2)
		f.e.cycle(ctx, false)
		if f.s.values["section"].Pending == nil || len(f.r.calls) != 1 {
			t.Fatal("missing transaction")
		}
		if success {
			f.r.successAt = 1
		}
		f.restart()
		f.cycles(1)
		s := f.s.values["section"]
		expected := original()
		if success {
			expected = candidate()
		}
		if s.Attempts != 1 || s.Pending != nil || len(f.r.calls) != 1 || !equalFields(f.r.tunnels[0].Fields, expected) {
			t.Fatal(s, f.r.calls, f.r.tunnels)
		}
	}
}

func TestConflictsAndLicense(t *testing.T) {
	for _, applyConflict := range []bool{true, false} {
		f := setup("warp")
		f.r.conflict, f.r.rollbackConflict = applyConflict, !applyConflict
		f.cycles(3)
		if *f.r.tunnels[0].Fields["key"] != "manual" {
			t.Fatal("manual edit lost")
		}
		s := f.s.values["section"]
		if s.Attempts != 1 || s.Paused == applyConflict {
			t.Fatal(s)
		}
	}
	f := setup("warp")
	f.r.tunnels[0].Licensed = true
	f.cycles(8)
	if len(f.r.calls) != 0 || f.s.values["section"].Attempts != 0 {
		t.Fatal("unverified license spent a registration")
	}
}

func TestServerBackoff(t *testing.T) {
	f := setup("warp")
	f.r.generateReason, f.r.retry = "rate_limit", 900
	f.cycles(3)
	f.cycles(2)
	if len(f.r.calls) != 1 {
		t.Fatal(f.r.calls)
	}
	f.cycles(1)
	if len(f.r.calls) != 2 || f.s.values["section"].RetrySeconds != 900 {
		t.Fatal(f.r.calls)
	}
}

func TestObfuscationFieldAllowlist(t *testing.T) {
	got := fields{}
	if err := generateObfuscation(got); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(obfuscationKeys) {
		t.Fatal(got)
	}
	for _, name := range obfuscationKeys {
		if _, ok := got["amnezia_"+name]; !ok {
			t.Fatal(name)
		}
	}
}
