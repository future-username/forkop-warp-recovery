// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestForkopExitProbe(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		reply   string
		control string
		want    string
		reason  string
	}{
		{"verified WARP", 200, `{"outbound":"My section/WARP","ipv4":{"address":"192.0.2.1"}}`, "", "healthy", ""},
		{"selected fallback cannot verify WARP", 200, `{"outbound":"fallback","ipv4":{"address":"192.0.2.1"}}`, "", "unknown", "no_binding"},
		{"malformed success", 200, `{"outbound":"My section/WARP","ipv4":{"address":"bad"}}`, "", "unknown", "no_binding"},
		{"missing API", 404, "", "", "unknown", "no_binding"},
		{"both routes fail", 503, "", "", "waiting", "no_control"},
		{"only WARP fails", 504, "", `{"outbound":"direct-out","ipv6":{"address":"2001:db8::1"}}`, "failed", "warp_unreachable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			get := func(_ context.Context, path string, _ time.Duration) (clashReply, error) {
				switch {
				case path == "/proxies":
					return clashReply{200, `{"proxies":{"My section/WARP":{"type":"WARP"},"direct-out":{"type":"Direct"}}}`}, nil
				case strings.HasPrefix(path, "/proxies/My%20section%2FWARP/exit?"):
					return clashReply{tt.status, tt.reply}, nil
				case strings.HasPrefix(path, "/proxies/direct-out/exit?") && tt.control != "":
					return clashReply{200, tt.control}, nil
				default:
					return clashReply{}, errors.New("unavailable")
				}
			}
			got := probeOutbound(context.Background(), get, routePlan{
				Timeout: 5, Direct: "direct-out", RegistrationReady: true,
			}, "My section/WARP", "tunnel_warp")
			if got.State != tt.want || got.Reason != tt.reason {
				t.Fatalf("got %+v, want %s/%s", got, tt.want, tt.reason)
			}
		})
	}
}
