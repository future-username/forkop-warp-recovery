// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDiskJournalRoundTripAndCorruption(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	if err := privateDir(dir); err != nil {
		t.Fatal(err)
	}
	disk := diskStore(dir)
	now := time.Now()
	s := series{Began: now, Attempts: 4, Pending: &operation{ID: "warp", Version: "v1", Before: original(), After: candidate()}}
	if err := disk.Save("section", s); err != nil {
		t.Fatal(err)
	}
	e := newEngine(nil, disk)
	if err := disk.load(e); err != nil {
		t.Fatal(err)
	}
	loaded := e.series["section"]
	if loaded.Attempts != 4 || loaded.Pending == nil || !equalFields(loaded.Pending.After, candidate()) {
		t.Fatal(loaded)
	}
	path := filepath.Join(dir, "section.json")
	if err := os.WriteFile(path, []byte(`{"Schema":1,"Series":{"Attempts":0`), 0600); err != nil {
		t.Fatal(err)
	}
	e = newEngine(nil, disk)
	if err := disk.load(e); err != nil {
		t.Fatal(err)
	}
	if !e.blocked["section"] || len(e.series) != 0 {
		t.Fatal("corrupt journal reopened the budget")
	}
}

func TestAtomicReplacementAndSingleWriter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	if err := atomicWrite(path, []byte("owner")); err != nil {
		t.Fatal(err)
	}
	err := atomicReplace(path, []byte("candidate"), func() error { return errConflict })
	if !errors.Is(err, errConflict) {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "owner" {
		t.Fatal(string(got), err)
	}
	lock, err := lockFile(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	second, err := lockFile(ctx, path)
	if err == nil {
		second.Close()
		t.Fatal("two processes could reserve attempts")
	}
}
