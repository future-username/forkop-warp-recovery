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

type endpoint struct {
	Port     int
	Password string
}

type routePlan struct {
	Tunnels           []tunnel
	Primary           string
	Secondary         string
	PrimaryStatus     int
	SecondaryStatus   int
	Timeout           int
	Interval          int
	Threshold         int
	Ports             map[string]endpoint
	Registration      bool
	RegistrationReady bool
	Cascades          map[string]bool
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

func safeURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" &&
		u.User == nil && len(raw) <= 1024 && !strings.ContainsAny(raw, "\r\n\x00")
}

// Verify the listener's generation-specific SOCKS credentials before treating
// a failed HTTP request as evidence about the tunnel.
func authenticated(ctx context.Context, e endpoint) bool {
	if e.Port < 1024 || e.Port > 65535 || len(e.Password) != 48 {
		return false
	}
	if _, err := hex.DecodeString(e.Password); err != nil {
		return false
	}
	c, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(e.Port)))
	if err != nil {
		return false
	}
	defer c.Close()
	if c.SetDeadline(time.Now().Add(time.Second)) != nil {
		return false
	}
	buf := make([]byte, 2)
	if _, err = c.Write([]byte{5, 1, 2}); err != nil {
		return false
	}
	if _, err = io.ReadFull(c, buf); err != nil || buf[0] != 5 || buf[1] != 2 {
		return false
	}
	auth := append([]byte{1, 8}, "recovery"...)
	auth = append(append(auth, byte(len(e.Password))), e.Password...)
	if _, err = c.Write(auth); err != nil {
		return false
	}
	_, err = io.ReadFull(c, buf)
	return err == nil && buf[0] == 1 && buf[1] == 0
}

func httpStatus(ctx context.Context, e endpoint, target string, timeout int) (int, int64) {
	if !authenticated(ctx, e) {
		return -1, 0
	}
	// curl reads the credential from stdin, keeping it out of process arguments.
	input := fmt.Sprintf("proxy-user = \"recovery:%s\"\n", e.Password)
	start := time.Now()
	out, err := command(ctx, time.Duration(timeout+2)*time.Second, input, "/usr/bin/curl",
		"-q", "--config", "-", "--silent", "--noproxy", "", "--proxy",
		fmt.Sprintf("socks5h://127.0.0.1:%d", e.Port), "--proto", "=https",
		"--max-time", strconv.Itoa(timeout), "--head", "--output", "/dev/null",
		"--write-out", "%{http_code}", "--", target)
	if err != nil {
		// During a reload an authenticated listener may have disappeared.
		if !authenticated(ctx, e) {
			return -1, 0
		}
		return 0, 0
	}
	code, _ := strconv.Atoi(string(out))
	return code, max(1, time.Since(start).Milliseconds())
}

func (localRouter) Probe(ctx context.Context, t tunnel) probe {
	p, err := plan(ctx)
	if err != nil {
		return probe{State: "unknown", Reason: "router_read"}
	}
	var current *tunnel
	for i := range p.Tunnels {
		if p.Tunnels[i].ID == t.ID && p.Tunnels[i].Section == t.Section {
			current = &p.Tunnels[i]
			break
		}
	}
	target, ok := p.Ports[t.ID]
	if current == nil || !current.Enabled || !ok {
		return probe{State: "unknown", Reason: "no_binding"}
	}
	if !safeURL(p.Primary) || !safeURL(p.Secondary) || p.PrimaryStatus < 200 || p.PrimaryStatus > 299 ||
		p.SecondaryStatus < 200 || p.SecondaryStatus > 299 {
		return probe{State: "unknown", Reason: "probe_settings"}
	}
	first, _ := url.Parse(p.Primary)
	second, _ := url.Parse(p.Secondary)
	if strings.EqualFold(first.Hostname(), second.Hostname()) {
		return probe{State: "unknown", Reason: "probe_settings"}
	}
	targets := []struct {
		URL, Name string
		Code      int
	}{
		{p.Primary, "primary", p.PrimaryStatus}, {p.Secondary, "secondary", p.SecondaryStatus},
	}
	timeout := min(30, max(1, p.Timeout))
	for _, check := range targets {
		code, latency := httpStatus(ctx, target, check.URL, timeout)
		switch code {
		case -1:
			return probe{State: "unknown", Reason: "no_binding"}
		case check.Code:
			return probe{State: "healthy", Target: check.Name, Millis: latency}
		}
	}
	for _, check := range targets {
		code, _ := httpStatus(ctx, p.Ports["_direct"], check.URL, timeout)
		switch code {
		case -1:
			return probe{State: "unknown", Reason: "no_control"}
		case 0:
			return probe{State: "waiting", Reason: "wan_or_dns"}
		case check.Code:
		default:
			return probe{State: "waiting", Reason: "test_site"}
		}
		if p.Cascades[t.ID] {
			code, _ := httpStatus(ctx, p.Ports["_cascade_"+t.ID], check.URL, timeout)
			if code != check.Code {
				return probe{State: "waiting", Reason: "cascade"}
			}
		}
		if p.Registration {
			code, _ := httpStatus(ctx, p.Ports["_registration"], check.URL, timeout)
			if !p.RegistrationReady || code != check.Code {
				return probe{State: "waiting", Reason: "registration_route"}
			}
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
	args := []string{"/usr/bin/env", "-u", "HTTPS_PROXY", "-u", "HTTP_PROXY", "-u", "ALL_PROXY",
		"-u", "https_proxy", "-u", "http_proxy", "-u", "all_proxy", "-u", "NO_PROXY", "-u", "no_proxy"}
	if p.Registration {
		if !p.RegistrationReady {
			return nil, "registration_route", 0
		}
		args = append(args, "HTTPS_PROXY=http://127.0.0.1:4536")
	}
	args = append(args, "/usr/bin/sing-box", "--disable-color", "generate", "warp-profile", "--json")
	out, err := command(ctx, 45*time.Second, "", args...)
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
	_, err := command(ctx, 180*time.Second, "", "/etc/init.d/forkop", "reload", "warp_recovery")
	if err != nil {
		return err
	}
	for i := 0; i < 15; i++ {
		p, err := plan(ctx)
		if err == nil && (authenticated(ctx, p.Ports["_direct"]) || len(p.Ports) == 0 && !hasEnabled(p.Tunnels)) {
			return nil
		}
		if !sleep(ctx, 2*time.Second) {
			break
		}
	}
	return fmt.Errorf("forkop_not_ready")
}

func hasEnabled(items []tunnel) bool {
	for _, item := range items {
		if item.Enabled {
			return true
		}
	}
	return false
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
