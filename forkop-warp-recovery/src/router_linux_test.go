// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"testing"
	"time"
)

func TestOpenWrtFixtureConfigTransaction(t *testing.T) {
	if os.Getenv("FORKOP_RECOVERY_TEST_OPENWRT") != "1" {
		t.Skip("requires the disposable OpenWrt fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r := localRouter{}
	read := func() tunnel {
		t.Helper()
		items, err := r.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(items, func(t tunnel) bool { return t.ID == "tunnel_fixture" && t.Section == "lab_warp" })
		if i < 0 {
			t.Fatal("missing disposable fixture")
		}
		return items[i]
	}
	original := read()
	if id := original.Fields["warp_profile_id"]; id == nil || *id != "synthetic-id" {
		t.Fatal("fixture profile precondition failed")
	}
	after := maps.Clone(original.Fields)
	after["warp_profile_auth_token"] = value("test-candidate")
	if err := r.Change(ctx, original, "stale", original.Fields, after); !errors.Is(err, errConflict) {
		t.Fatal("stale config accepted", err)
	}
	if err := r.Change(ctx, original, original.Version, original.Fields, after); err != nil {
		t.Fatal("candidate write failed", err)
	}
	t.Cleanup(func() {
		if err := r.Change(context.Background(), original, "", after, original.Fields); err != nil {
			t.Error("fixture rollback failed", err)
		}
	})
	if !equalFields(read().Fields, after) {
		t.Fatal("candidate fields were not saved")
	}
	conflicting := maps.Clone(after)
	conflicting["warp_profile_auth_token"] = value("unrelated-write")
	if err := r.Change(ctx, original, "", conflicting, original.Fields); !errors.Is(err, errConflict) {
		t.Fatal("rollback accepted a version it did not own", err)
	}
	out, err := command(ctx, 2*time.Second, "", "/sbin/uci", "get", "forkop.tunnel_fixture.warp_port")
	if err != nil || string(out) != "2408\n" {
		t.Fatal("owner's port changed", err)
	}
}
