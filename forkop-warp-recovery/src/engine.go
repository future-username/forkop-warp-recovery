// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"context"
	"errors"
	"slices"
	"time"
)

const limit = 5

var backoff = [...]int{30, 60, 120, 240, 240}
var errConflict = errors.New("config_conflict")

type fields map[string]*string

type tunnel struct {
	ID, Section, Tag, Version      string
	Enabled, Obfuscation, Licensed bool
	Fields                         fields
}

type probe struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	Target string `json:"target,omitempty"`
	Millis int64  `json:"millis,omitempty"`
}

type operation struct {
	ID      string
	Version string
	Before  fields
	After   fields
}

type series struct {
	Began            time.Time
	Attempts         int
	LastID           string
	Reason           string
	Paused           bool
	RetrySeconds     int
	Pending          *operation
	Resolved         time.Time
	ResolvedAttempts int
	Affected         []string
	FailedAt         time.Time
}

type status struct {
	ID               string `json:"id"`
	Section          string `json:"section"`
	Tag              string `json:"tag"`
	Enabled          bool   `json:"enabled"`
	State            string `json:"state"`
	Reason           string `json:"reason,omitempty"`
	Attempts         int    `json:"attempts"`
	LastProbe        int64  `json:"lastProbe,omitempty"`
	LastSuccess      int64  `json:"lastSuccess,omitempty"`
	Next             int64  `json:"next,omitempty"`
	Resolved         int64  `json:"resolved,omitempty"`
	ResolvedAttempts int    `json:"resolvedAttempts,omitempty"`
	FailedAt         int64  `json:"failedAt,omitempty"`
	Target           string `json:"target,omitempty"`
	Millis           int64  `json:"millis,omitempty"`
}

type router interface {
	List(context.Context) ([]tunnel, error)
	Probe(context.Context, tunnel) probe
	Generate(context.Context, tunnel) (fields, string, int)
	Change(context.Context, tunnel, string, fields, fields) error
	Apply(context.Context, tunnel) error
}

type storage interface {
	Save(string, series) error
}

type engine struct {
	router    router
	store     storage
	series    map[string]series
	blocked   map[string]bool
	due       map[string]time.Time
	failures  map[string]int
	good      map[string]int
	members   map[string]string
	last      map[string]status
	now       func() time.Time
	wait      func(context.Context, time.Duration) bool
	interval  time.Duration
	confirm   time.Duration
	threshold int
	publish   func(map[string]status)
}

func newEngine(r router, s storage) *engine {
	return &engine{
		router: r, store: s, series: map[string]series{}, blocked: map[string]bool{},
		due: map[string]time.Time{}, failures: map[string]int{}, good: map[string]int{},
		members: map[string]string{}, last: map[string]status{}, now: time.Now,
		wait: sleep, interval: time.Minute, confirm: 15 * time.Second, threshold: 3,
		publish: func(map[string]status) {},
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (e *engine) save(section string, s series) bool {
	if e.store.Save(section, s) != nil {
		e.blocked[section] = true
		return false
	}
	e.series[section] = s
	return true
}

func (e *engine) record(t tunnel, p probe) {
	st := e.last[t.ID]
	st.ID, st.Section, st.Tag, st.Enabled = t.ID, t.Section, t.Tag, t.Enabled
	st.State, st.Reason, st.Target, st.Millis = p.State, p.Reason, p.Target, p.Millis
	st.LastProbe = e.now().Unix()
	if p.State == "healthy" {
		st.LastSuccess = st.LastProbe
	}
	e.last[t.ID] = st
}

func (e *engine) update() {
	for id, st := range e.last {
		s := e.series[st.Section]
		st.Attempts, st.ResolvedAttempts, st.Resolved = s.Attempts, s.ResolvedAttempts, unix(s.Resolved)
		st.FailedAt = unix(s.FailedAt)
		st.Next = e.now().Add(e.interval).Unix()
		switch {
		case e.blocked[st.Section]:
			st.State, st.Reason = "paused", "journal"
		case s.Paused:
			st.State, st.Reason = "paused", s.Reason
		case !st.Enabled:
		case s.Pending != nil && s.Pending.ID == id:
			st.State = "recovering"
		case !s.Began.IsZero() && s.Attempts == limit:
			st.State, st.Reason = "exhausted", s.Reason
		case e.due[st.Section].After(e.now()) && st.State == "failed":
			st.State, st.Reason = "waiting", s.Reason
			st.Next = unix(e.due[st.Section])
		}
		e.last[id] = st
	}
	e.publish(e.last)
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func (e *engine) cycle(ctx context.Context, manual bool) {
	items, err := e.router.List(ctx)
	if err != nil {
		for id, st := range e.last {
			st.State, st.Reason, st.Millis = "unknown", "router_read", 0
			e.last[id] = st
		}
		clear(e.failures)
		clear(e.good)
		e.update()
		return
	}
	if !manual {
		e.resume(ctx, items)
		items, err = e.router.List(ctx)
		if err != nil {
			return
		}
	}
	slices.SortFunc(items, func(a, b tunnel) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	groups := map[string][]tunnel{}
	seen := map[string]bool{}
	for _, t := range items {
		seen[t.ID] = true
		if !t.Enabled {
			delete(e.failures, t.ID)
			e.record(t, probe{State: "disabled"})
			continue
		}
		groups[t.Section] = append(groups[t.Section], t)
	}
	for id := range e.last {
		if !seen[id] {
			delete(e.last, id)
			delete(e.failures, id)
		}
	}
	for section := range e.members {
		if len(groups[section]) == 0 {
			delete(e.members, section)
			delete(e.good, section)
		}
	}
	for section, group := range groups {
		memberKey := ""
		for _, t := range group {
			memberKey += t.ID + "\n"
		}
		if memberKey != e.members[section] {
			e.members[section], e.good[section] = memberKey, 0
			for _, t := range group {
				delete(e.failures, t.ID)
			}
		}
		allGood := true
		for _, t := range group {
			p := e.router.Probe(ctx, t)
			e.record(t, p)
			allGood = allGood && p.State == "healthy"
			if p.State == "failed" && !manual {
				e.failures[t.ID] = min(e.threshold, e.failures[t.ID]+1)
			} else if p.State != "failed" {
				delete(e.failures, t.ID)
			}
		}
		if manual || ctx.Err() != nil || e.blocked[section] {
			continue
		}
		e.advance(ctx, section, group, allGood)
	}
	e.update()
}

func (e *engine) advance(ctx context.Context, section string, group []tunnel, allGood bool) {
	s := e.series[section]
	if s.Pending != nil {
		return
	}
	affected := slices.Clone(s.Affected)
	for _, t := range group {
		if e.failures[t.ID] >= e.threshold && e.last[t.ID].State == "failed" && !slices.Contains(affected, t.ID) {
			affected = append(affected, t.ID)
		}
	}
	if len(affected) != len(s.Affected) {
		s.Affected = affected
		if s.Began.IsZero() {
			s.Began = e.now()
		}
		if !e.save(section, s) {
			return
		}
	}
	if allGood {
		for _, id := range s.Affected {
			if !slices.ContainsFunc(group, func(t tunnel) bool { return t.ID == id }) {
				e.good[section] = 0
				return
			}
		}
		e.good[section]++
		if !s.Began.IsZero() && e.good[section] >= 2 {
			e.save(section, series{Resolved: e.now(), ResolvedAttempts: s.Attempts})
			delete(e.due, section)
		}
		return
	}
	e.good[section] = 0
	if s.Paused || s.Attempts >= limit || e.due[section].After(e.now()) {
		return
	}
	start := 0
	for i, t := range group {
		if t.ID <= s.LastID {
			start = (i + 1) % len(group)
		}
	}
	for i := range group {
		t := group[(start+i)%len(group)]
		if e.failures[t.ID] >= e.threshold && e.last[t.ID].State == "failed" {
			e.attempt(ctx, t, s, len(group) == 1 && len(s.Affected) == 1)
			return
		}
	}
}

func (e *engine) attempt(ctx context.Context, t tunnel, s series, onlyMember bool) {
	items, err := e.router.List(ctx)
	if err != nil {
		return
	}
	i := slices.IndexFunc(items, func(item tunnel) bool {
		return item.ID == t.ID && item.Section == t.Section && item.Enabled && item.Version == t.Version
	})
	if i < 0 {
		return
	}
	t = items[i]
	p := e.router.Probe(ctx, t)
	if p.State != "failed" || ctx.Err() != nil {
		e.record(t, p)
		delete(e.failures, t.ID)
		return
	}
	if s.Began.IsZero() {
		s.Began = e.now()
	}
	if t.Licensed {
		if s.Reason != "license_unverified" || s.LastID != t.ID {
			s.Reason, s.LastID, s.FailedAt = "license_unverified", t.ID, e.now()
			e.save(t.Section, s)
		}
		e.record(t, probe{State: "waiting", Reason: "license_unverified"})
		e.due[t.Section] = e.now().Add(e.interval)
		return
	}
	s.Attempts++
	s.LastID, s.Reason = t.ID, ""
	s.Pending = &operation{ID: t.ID, Version: t.Version, Before: t.Fields}
	if !e.save(t.Section, s) {
		return
	}
	e.update()
	after, reason, retry := e.router.Generate(ctx, t)
	if reason != "" {
		s.Paused = reason == "authorization"
		e.finish(t, s, reason, retry)
		return
	}
	pending := *s.Pending
	pending.After = after
	s.Pending = &pending
	if !e.save(t.Section, s) {
		return
	}
	err = e.router.Change(ctx, t, pending.Version, pending.Before, after)
	if errors.Is(err, errConflict) {
		e.finish(t, s, "config_conflict", 0)
		return
	}
	if err != nil && ctx.Err() == nil {
		items, listErr := e.router.List(ctx)
		if listErr == nil && slices.ContainsFunc(items, func(item tunnel) bool {
			return item.ID == t.ID && item.Section == t.Section && equalFields(item.Fields, pending.Before)
		}) {
			e.finish(t, s, "config_write", 0)
			return
		}
	}
	if err == nil && e.router.Apply(ctx, t) == nil && e.verify(ctx, t, after) {
		if onlyMember {
			items, err := e.router.List(ctx)
			count := 0
			for _, item := range items {
				if item.Section == t.Section && item.Enabled {
					count++
				}
			}
			if err == nil && count == 1 {
				e.save(t.Section, series{Resolved: e.now(), ResolvedAttempts: s.Attempts})
				delete(e.due, t.Section)
				delete(e.failures, t.ID)
				return
			}
		}
		e.finish(t, s, "", 0)
		return
	}
	if ctx.Err() == nil {
		e.rollback(ctx, t, s, "verification_or_apply")
	}
}

func (e *engine) verify(ctx context.Context, t tunnel, expected fields) bool {
	for i := 0; i < 2; i++ {
		if i != 0 && !e.wait(ctx, e.confirm) {
			return false
		}
		p := e.router.Probe(ctx, t)
		e.record(t, p)
		if p.State != "healthy" {
			return false
		}
	}
	items, err := e.router.List(ctx)
	return ctx.Err() == nil && err == nil && slices.ContainsFunc(items, func(item tunnel) bool {
		return item.ID == t.ID && item.Section == t.Section && item.Enabled && equalFields(item.Fields, expected)
	})
}

func (e *engine) finish(t tunnel, s series, reason string, retry int) {
	s.Pending, s.Reason = nil, reason
	if reason == "" && e.last[t.ID].State != "healthy" {
		s.Reason = "interrupted"
	}
	if s.Reason != "" {
		s.FailedAt = e.now()
	}
	s.RetrySeconds = max(backoff[s.Attempts-1], retry)
	if e.save(t.Section, s) {
		e.due[t.Section] = e.now().Add(time.Duration(s.RetrySeconds) * time.Second)
	}
}

func (e *engine) rollback(ctx context.Context, t tunnel, s series, reason string) {
	op := s.Pending
	if e.router.Change(ctx, t, "", op.After, op.Before) != nil || e.router.Apply(ctx, t) != nil {
		s.Paused, s.Reason = true, "rollback_conflict_or_failed"
		e.save(t.Section, s)
		return
	}
	e.finish(t, s, reason, 0)
}

func (e *engine) resume(ctx context.Context, items []tunnel) {
	for section, s := range e.series {
		if s.Paused || s.Pending == nil || e.blocked[section] || ctx.Err() != nil {
			continue
		}
		op := s.Pending
		t := tunnel{ID: op.ID, Section: section}
		for _, item := range items {
			if item.ID == t.ID && item.Section == section {
				t = item
				break
			}
		}
		switch {
		case op.After == nil:
			e.finish(t, s, "interrupted", 0)
		case equalFields(t.Fields, op.After):
			if t.Enabled && e.router.Apply(ctx, t) == nil && e.verify(ctx, t, op.After) {
				e.finish(t, s, "", 0)
			} else if ctx.Err() == nil {
				e.rollback(ctx, t, s, "interrupted")
			}
		case equalFields(t.Fields, op.Before):
			if e.router.Apply(ctx, t) == nil {
				e.finish(t, s, "interrupted", 0)
			} else if ctx.Err() == nil {
				s.Paused, s.Reason = true, "rollback_conflict_or_failed"
				e.save(section, s)
			}
		default:
			s.Paused, s.Reason = true, "rollback_conflict_or_failed"
			e.save(section, s)
		}
	}
}

func equalFields(a, b fields) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	for k, x := range a {
		y, ok := b[k]
		if !ok || (x == nil) != (y == nil) || x != nil && *x != *y {
			return false
		}
	}
	return true
}
