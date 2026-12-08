// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

const journalDir = "/etc/forkop-warp-recovery"
const runtimeDir = "/var/run/forkop-warp-recovery"

func run(ctx context.Context) error {
	if err := privateDir(journalDir); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(journalDir)); err != nil {
		return err
	}
	if err := privateDir(runtimeDir); err != nil {
		return err
	}
	guard := filepath.Join(runtimeDir, "service.lock")
	f, err := os.OpenFile(guard, os.O_CREATE|os.O_RDONLY, 0600)
	if err != nil {
		return err
	}
	f.Close()
	lock, err := lockFile(ctx, guard)
	if err != nil {
		return err
	}
	defer lock.Close()
	f, err = os.OpenFile(filepath.Join(runtimeDir, "settings.lock"), os.O_CREATE|os.O_RDONLY, 0600)
	if err != nil {
		return err
	}
	f.Close()
	store := diskStore(journalDir)
	e := newEngine(localRouter{}, store)
	if err = store.load(e); err != nil {
		return err
	}
	for section, s := range e.series {
		if s.Attempts > 0 && s.Attempts <= limit && !s.Began.IsZero() {
			delay := max(backoff[s.Attempts-1], s.RetrySeconds)
			e.due[section] = e.now().Add(time.Duration(delay) * time.Second)
		}
	}
	e.publish = func(items map[string]status) {
		data, err := json.Marshal(struct {
			Items map[string]status `json:"items"`
		}{items})
		if err == nil {
			_ = atomicWrite(filepath.Join(runtimeDir, "status.json"), data)
		}
	}
	var next time.Time
	for ctx.Err() == nil {
		reloadPath := filepath.Join(runtimeDir, "reload")
		if os.Remove(reloadPath) == nil {
			_ = (localRouter{}).Apply(ctx, tunnel{})
			next = time.Time{}
		}
		manualPath := filepath.Join(runtimeDir, "check")
		if _, err := os.Stat(manualPath); err == nil {
			e.cycle(ctx, true)
			_ = os.Remove(manualPath)
		} else if !time.Now().Before(next) {
			if config, err := plan(ctx); err == nil {
				e.interval = time.Duration(max(15, min(config.Interval, 3600))) * time.Second
				e.threshold = max(3, min(config.Threshold, 10))
			}
			e.cycle(ctx, false)
			next = time.Now().Add(e.interval)
			for section, due := range e.due {
				s := e.series[section]
				if s.Attempts > 0 && s.Attempts < limit && !s.Paused && due.After(time.Now()) && due.Before(next) {
					next = due
				}
			}
		}
		sleep(ctx, time.Second)
	}
	return nil
}

func rpc(ctx context.Context, method string) error {
	switch method {
	case "status":
		raw, err := os.ReadFile(filepath.Join(runtimeDir, "status.json"))
		if err != nil {
			fmt.Println(`{"items":{}}`)
		} else {
			fmt.Println(string(raw))
		}
	case "check":
		if err := privateDir(runtimeDir); err != nil {
			return err
		}
		f, err := os.OpenFile(filepath.Join(runtimeDir, "check"), os.O_CREATE|os.O_EXCL, 0600)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if f != nil {
			f.Close()
		}
		fmt.Println(`{"queued":true}`)
	case "watch":
		var data struct {
			ID      string `json:"id"`
			Enabled *bool  `json:"enabled"`
		}
		if json.NewDecoder(io.LimitReader(os.Stdin, 2048)).Decode(&data) != nil || !identifier.MatchString(data.ID) || data.Enabled == nil {
			return fmt.Errorf("invalid_request")
		}
		lock, err := lockFile(ctx, filepath.Join(runtimeDir, "settings.lock"))
		if err != nil {
			return err
		}
		defer lock.Close()
		p, err := plan(ctx)
		if err != nil {
			return err
		}
		var found *tunnel
		for i := range p.Tunnels {
			if p.Tunnels[i].ID == data.ID {
				found = &p.Tunnels[i]
				break
			}
		}
		if found == nil {
			return fmt.Errorf("unknown_tunnel")
		}
		if found.Enabled != *data.Enabled {
			value := "0"
			if *data.Enabled {
				value = "1"
			}
			path := "forkop_warp_recovery." + data.ID
			input := "set " + path + "=watch\nset " + path + ".enabled=" + value + "\ncommit forkop_warp_recovery\n"
			if _, err = command(ctx, 8*time.Second, input, "/sbin/uci", "batch"); err != nil {
				return err
			}
		}
		f, err := os.OpenFile(filepath.Join(runtimeDir, "reload"), os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		f.Close()
		fmt.Println(`{"saved":true}`)
	default:
		return fmt.Errorf("unknown_method")
	}
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	if len(os.Args) == 1 {
		err = run(ctx)
	} else if len(os.Args) == 3 && os.Args[1] == "rpc" {
		err = rpc(ctx, os.Args[2])
	} else {
		err = fmt.Errorf("invalid_command")
	}
	if err != nil {
		// Subprocess errors may contain secrets. Report a generic failure.
		fmt.Fprintln(os.Stderr, "forkop-warp-recovery: operation failed")
		os.Exit(1)
	}
}
