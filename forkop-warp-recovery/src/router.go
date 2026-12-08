// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const forkopConfig = "/etc/config/forkop"
const recoveryConfig = "/etc/config/forkop_warp_recovery"
const bridge = "/usr/share/forkop-warp-recovery/router.uc"

var identifier = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,62}$`)
var profileValue = regexp.MustCompile(`^[A-Za-z0-9_.=+/:-]+$`)
var retryAfter = regexp.MustCompile(`(?i)retry-after\s*[:=]\s*([0-9]{1,8})`)
var rateLimited = regexp.MustCompile(`\b429\b`)
var unauthorized = regexp.MustCompile(`\b(401|403)\b`)
var profileKeys = []string{"id", "auth_token", "private_key"}
var obfuscationKeys = []string{
	"jc", "jmin", "jmax", "i1", "i2", "i3", "i4", "i5",
	"content_padding_addition", "rekey_after_time", "rekey_timeout",
	"reject_after_time", "keepalive_timeout", "max_handshake_attempts",
}

type localRouter struct{}

type routePlan struct {
	Tunnels           []tunnel
	Timeout           int
	Interval          int
	Threshold         int
	Bound             map[string]bool
	Direct            string
	Registration      string
	RegistrationReady bool
	Cascades          map[string]string
}

func command(ctx context.Context, timeout time.Duration, input string, args ...string) ([]byte, error) {
	run, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(run, args[0], args[1:]...)
	cmd.WaitDelay = time.Second
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	return cmd.Output()
}

func revision(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

func plan(ctx context.Context) (routePlan, error) {
	var p routePlan
	raw, err := os.ReadFile(forkopConfig)
	if err != nil {
		return p, err
	}
	selection, err := os.ReadFile(recoveryConfig)
	if err != nil {
		return p, err
	}
	out, err := command(ctx, 10*time.Second, "", "/usr/bin/ucode", bridge)
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(out, &p); err != nil {
		return p, err
	}
	current, err := os.ReadFile(forkopConfig)
	if err != nil || !bytes.Equal(raw, current) {
		return p, errConflict
	}
	current, err = os.ReadFile(recoveryConfig)
	if err != nil || !bytes.Equal(selection, current) {
		return p, errConflict
	}
	for i := range p.Tunnels {
		p.Tunnels[i].Version = revision(raw) + ":" + revision(selection)
	}
	return p, nil
}

func (localRouter) List(ctx context.Context) ([]tunnel, error) {
	p, err := plan(ctx)
	return p.Tunnels, err
}

type clashReply struct {
	Status int
	Body   string
}

type clashRequester func(context.Context, string, time.Duration) (clashReply, error)

func clashGET(ctx context.Context, path string, timeout time.Duration) (clashReply, error) {
	var response clashReply
	out, err := command(ctx, timeout+12*time.Second, "", "/usr/bin/forkop", "clash_api", "GET", path)
	if err != nil {
		return response, err
	}
	err = json.Unmarshal(out, &response)
	return response, err
}

// A valid trace requires TLS, HTTP 200 and a parsed exit address in sing-box.
// Wrong tags, absent endpoints and controller errors remain inconclusive.
func exitTrace(ctx context.Context, get clashRequester, tag string, timeout time.Duration, exact bool) (string, int64) {
	if tag == "" {
		return "unknown", 0
	}
	started := time.Now()
	path := "/proxies/" + url.PathEscape(tag) + "/exit?timeout=" + strconv.FormatInt(timeout.Milliseconds(), 10)
	r, err := get(ctx, path, timeout)
	if err != nil || ctx.Err() != nil {
		return "unknown", 0
	}
	switch r.Status {
	case 503, 504:
		return "failed", 0
	case 200:
		var trace struct {
			Outbound string
			IPv4     struct{ Address string }
			IPv6     struct{ Address string }
		}
		if json.Unmarshal([]byte(r.Body), &trace) == nil && trace.Outbound != "" &&
			(!exact || trace.Outbound == tag) && (net.ParseIP(trace.IPv4.Address) != nil || net.ParseIP(trace.IPv6.Address) != nil) {
			return "healthy", max(1, time.Since(started).Milliseconds())
		}
	}
	return "unknown", 0
}

func (localRouter) Probe(ctx context.Context, t tunnel) probe {
	p, err := plan(ctx)
	if err != nil {
		return probe{State: "unknown", Reason: "router_read"}
	}
	for _, current := range p.Tunnels {
		if current.ID == t.ID && current.Section == t.Section && current.Enabled && p.Bound[t.ID] {
			return probeOutbound(ctx, clashGET, p, current.Tag, t.ID)
		}
	}
	return probe{State: "unknown", Reason: "no_binding"}
}

func probeOutbound(ctx context.Context, get clashRequester, p routePlan, tag, id string) probe {
	timeout := time.Duration(min(30, max(1, p.Timeout))) * time.Second
	var inventory struct {
		Proxies map[string]struct{ Type string }
	}
	r, err := get(ctx, "/proxies", 5*time.Second)
	if err != nil || r.Status != 200 || json.Unmarshal([]byte(r.Body), &inventory) != nil || inventory.Proxies[tag].Type != "WARP" {
		return probe{State: "unknown", Reason: "no_binding"}
	}
	state, latency := exitTrace(ctx, get, tag, timeout, true)
	switch state {
	case "healthy":
		return probe{State: state, Target: "cloudflare_trace", Millis: latency}
	case "unknown":
		return probe{State: state, Reason: "no_binding"}
	}
	if inventory.Proxies[p.Direct].Type != "Direct" {
		return probe{State: "unknown", Reason: "no_control"}
	}
	if direct, _ := exitTrace(ctx, get, p.Direct, timeout, true); direct != "healthy" {
		return probe{State: "waiting", Reason: "no_control"}
	}
	if cascade := p.Cascades[id]; cascade != "" {
		if upstream, _ := exitTrace(ctx, get, cascade, timeout, false); upstream != "healthy" {
			return probe{State: "waiting", Reason: "cascade"}
		}
	}
	if !p.RegistrationReady {
		return probe{State: "waiting", Reason: "registration_route"}
	}
	if p.Registration != "" {
		if registration, _ := exitTrace(ctx, get, p.Registration, timeout, false); !p.RegistrationReady || registration != "healthy" {
			return probe{State: "waiting", Reason: "registration_route"}
		}
	}
	return probe{State: "failed", Reason: "warp_unreachable"}
}

func (localRouter) Generate(ctx context.Context, t tunnel) (fields, string, int) {
	p, err := plan(ctx)
	if err != nil {
		return nil, "router_read", 0
	}
	current := false
	for _, item := range p.Tunnels {
		current = current || item.ID == t.ID && item.Section == t.Section && item.Enabled && item.Version == t.Version
	}
	if !current || t.Licensed {
		return nil, "config_conflict", 0
	}
	if !p.RegistrationReady {
		return nil, "registration_route", 0
	}
	out, err := command(ctx, 45*time.Second, "", "/usr/bin/forkop", "generate_warp_profile")
	if err != nil {
		detail := string(out)
		if failure, ok := err.(*exec.ExitError); ok {
			detail += string(failure.Stderr)
		}
		if rateLimited.MatchString(detail) {
			seconds := 300
			if match := retryAfter.FindStringSubmatch(detail); match != nil {
				seconds, _ = strconv.Atoi(match[1])
			}
			return nil, "rate_limit", max(seconds, 30)
		}
		if unauthorized.MatchString(detail) {
			return nil, "authorization", 0
		}
		return nil, "generation", 0
	}
	var response map[string]string
	if json.Unmarshal(out, &response) != nil {
		return nil, "invalid_profile", 0
	}
	result := fields{}
	for _, name := range profileKeys {
		value := response[name]
		if len(value) > 2048 || !profileValue.MatchString(value) {
			return nil, "invalid_profile", 0
		}
		result["warp_profile_"+name] = &value
	}
	key, err := base64.StdEncoding.Strict().DecodeString(response["private_key"])
	if err != nil || len(key) != 32 || bytes.Equal(key, make([]byte, 32)) {
		return nil, "invalid_profile", 0
	}
	if t.Obfuscation {
		if err := generateObfuscation(result); err != nil {
			return nil, "obfuscation", 0
		}
	}
	return result, "", 0
}

// Mirrors the one-sided options generated by Forkop 2.0.0's wireguard.ts.
func generateObfuscation(candidate fields) error {
	random := make([]byte, 12)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	set := func(k, v string) { candidate["amnezia_"+k] = &v }
	number := func(i, low, high int) int { return low + int(random[i])*(high-low+1)/256 }
	rangeValue := func(k string, from, to int) { set(k, fmt.Sprintf("%d-%d", from, to)) }
	jmin := number(0, 40, 89)
	set("jc", strconv.Itoa(number(1, 3, 6)))
	// One byte offers exactly 256 outcomes, enough for this range.
	set("jmin", strconv.Itoa(jmin))
	set("jmax", strconv.Itoa(jmin+number(2, 50, 250)))
	names := []string{"yandex.ru", "vk.com", "mail.ru", "ok.ru", "avito.ru", "ozon.ru",
		"google.com", "apple.com", "icloud.com", "microsoft.com", "wikipedia.org", "github.com"}
	labels := []byte{}
	for _, label := range strings.Split(names[number(3, 0, len(names)-1)], ".") {
		labels = append(append(labels, byte(len(label))), label...)
	}
	set("i1", "<r 2><b 0x01000001000000000000"+hex.EncodeToString(labels)+"0000010001>")
	for _, k := range []string{"i2", "i3", "i4", "i5"} {
		candidate["amnezia_"+k] = nil
	}
	padding, rekey, retry := number(4, 8, 24), number(5, 100, 120), number(6, 3, 6)
	last := rekey + number(7, 10, 40)
	reject := last + number(8, 30, 60)
	keepalive, attempts := number(9, 8, 12), number(10, 15, 25)
	rangeValue("content_padding_addition", padding, padding+number(11, 8, 40))
	rangeValue("rekey_after_time", rekey, last)
	rangeValue("rekey_timeout", retry, retry+number(0, 1, 4))
	rangeValue("reject_after_time", reject, reject+number(1, 30, 90))
	rangeValue("keepalive_timeout", keepalive, keepalive+number(2, 2, 8))
	rangeValue("max_handshake_attempts", attempts, attempts+number(3, 5, 25))
	return nil
}

func (localRouter) Apply(ctx context.Context, _ tunnel) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var started struct {
		Success bool
		JobID   string `json:"job_id"`
	}
	out, err := command(ctx, 10*time.Second, "", "/usr/bin/forkop", "service_action_async", "reload")
	if err != nil || json.Unmarshal(out, &started) != nil || !started.Success || started.JobID == "" {
		return fmt.Errorf("forkop_reload_rejected")
	}
	for ctx.Err() == nil {
		out, err = command(ctx, 10*time.Second, "", "/usr/bin/forkop", "get_ui_state")
		var state struct {
			Actions struct {
				Service []struct {
					JobID            string `json:"job_id"`
					Success, Running bool
				}
			}
			Service struct {
				Forkop struct {
					Running int
					Busy    *string
				}
			}
		}
		if err == nil && json.Unmarshal(out, &state) == nil {
			for _, job := range state.Actions.Service {
				if job.JobID != started.JobID || job.Running {
					continue
				}
				if !job.Success {
					return fmt.Errorf("forkop_reload_failed")
				}
				_, pending := os.Stat("/var/run/forkop/reload.pending")
				_, locked := os.Stat("/var/run/forkop.reload.lock")
				if state.Service.Forkop.Running == 1 && state.Service.Forkop.Busy == nil && os.IsNotExist(pending) && os.IsNotExist(locked) {
					return nil
				}
			}
		}
		if !sleep(ctx, 2*time.Second) {
			break
		}
	}
	return fmt.Errorf("forkop_not_ready")
}

func quoted(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }

func (localRouter) Change(ctx context.Context, t tunnel, version string, from, to fields) error {
	if !identifier.MatchString(t.ID) || !identifier.MatchString(t.Section) || len(to) == 0 || len(from) != len(to) {
		return errConflict
	}
	p, err := plan(ctx)
	if err != nil {
		return err
	}
	matching := false
	for _, item := range p.Tunnels {
		if item.ID == t.ID && item.Section == t.Section && equalFields(item.Fields, from) &&
			(version == "" || item.Enabled && item.Version == version) {
			matching = true
			version = item.Version
			break
		}
	}
	if !matching {
		return errConflict
	}
	settingsLock, err := lockFile(ctx, filepath.Join(runtimeDir, "settings.lock"))
	if err != nil {
		return err
	}
	defer settingsLock.Close()
	lock, err := lockFile(ctx, forkopConfig)
	if err != nil {
		return err
	}
	defer lock.Close()
	raw, err := io.ReadAll(lock)
	if err != nil {
		return err
	}
	selection, err := os.ReadFile(recoveryConfig)
	if err != nil || revision(raw)+":"+revision(selection) != version {
		return errConflict
	}
	dir, err := os.MkdirTemp("/tmp", "forkop-warp-uci-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	confdir, savedir, empty := filepath.Join(dir, "config"), filepath.Join(dir, "delta"), filepath.Join(dir, "empty")
	for _, path := range []string{confdir, savedir, empty} {
		if err = os.Mkdir(path, 0700); err != nil {
			return err
		}
	}
	staged := filepath.Join(confdir, "forkop")
	if err = os.WriteFile(staged, raw, 0600); err != nil {
		return err
	}
	var input strings.Builder
	allowed := map[string]bool{}
	for _, name := range profileKeys {
		allowed["warp_profile_"+name] = true
	}
	for _, name := range obfuscationKeys {
		allowed["amnezia_"+name] = true
	}
	for key, value := range to {
		original, exists := from[key]
		if !allowed[key] || !exists {
			return errConflict
		}
		path := "forkop." + t.ID + "." + key
		if value == nil && original != nil {
			fmt.Fprintln(&input, "delete", path)
		}
		if value != nil {
			if strings.ContainsAny(*value, "\x00\r\n") {
				return errConflict
			}
			fmt.Fprintln(&input, "set", path+"="+quoted(*value))
		}
	}
	uci := []string{"/sbin/uci", "-c", confdir, "-C", empty, "-t", savedir}
	if _, err = command(ctx, 10*time.Second, input.String(), append(uci, "batch")...); err != nil {
		return err
	}
	exported, err := command(ctx, 10*time.Second, "", append(uci, "-N", "export", "forkop")...)
	if err != nil {
		return err
	}
	raw, found := bytes.CutPrefix(exported, []byte("package forkop\n"))
	if !found || len(raw) == 0 {
		return fmt.Errorf("invalid_uci_export")
	}
	if err = os.WriteFile(staged, raw, 0600); err != nil {
		return err
	}
	out, err := command(ctx, 10*time.Second, "", "/usr/bin/ucode", bridge, "staged", confdir, empty, t.ID, t.Section)
	if err != nil {
		return err
	}
	var checked fields
	if json.Unmarshal(out, &checked) != nil || !equalFields(checked, to) {
		return fmt.Errorf("invalid_staged_config")
	}
	return atomicReplace(forkopConfig, raw, func() error {
		return checkSameFile(lock, forkopConfig)
	})
}
