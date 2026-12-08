// SPDX-License-Identifier: GPL-2.0-or-later
// Run on a disposable OpenWrt instance with the four APKs installed.
unshift(REQUIRE_SEARCH_PATH, "/usr/lib/forkop/*.uc", "/usr/share/forkop-warp-recovery/*.uc");
let probes = require("probes");
let data = {
    inbounds: [{
        type: "socks", tag: "forkop-warp-recovery-t-warp_test", listen: "127.0.0.1", listen_port: 47000,
        users: [{ username: "recovery", password: "example" }]
    }],
    route: { rules: [{ inbound: "forkop-warp-recovery-t-warp_test", action: "route", outbound: "Section/Tunnel" }] }
};

function expect(ok, message) {
    if (!ok)
        die(message);
}

expect(probes.binding(data, "t-warp_test", "Section/Tunnel")?.Port == 47000, "WARP binding missing");
expect(probes.binding(data, "t-warp_test", "Section/Fallback") == null, "Fallback treated as WARP");
unshift(data.route.rules, { action: "route", outbound: "direct-out" });
expect(probes.binding(data, "t-warp_test", "Section/Tunnel") == null, "Earlier rule could intercept the probe");
print("probe-binding: OK\n");
