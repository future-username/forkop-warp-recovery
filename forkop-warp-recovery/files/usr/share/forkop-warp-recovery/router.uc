// SPDX-License-Identifier: GPL-2.0-or-later
unshift(REQUIRE_SEARCH_PATH, "/usr/lib/forkop/*.uc", "/usr/share/forkop-warp-recovery/*.uc");
let fs = require("fs");
let uci = require("uci");
let connections = require("config.connections");
let constants = require("singbox.constants");
let core = require("core.constants");
let common = require("core.common");
let amnezia = require("singbox.amnezia");
let probes = require("probes");

function same(a, b) {
    if (type(a) != type(b))
        return false;
    if (type(a) == "array") {
        if (length(a) != length(b))
            return false;
        for (let i = 0; i < length(a); i++)
            if (!same(a[i], b[i]))
                return false;
        return true;
    }
    if (type(a) == "object") {
        let names = keys(a);
        return length(names) == length(keys(b)) &&
            length(filter(names, (k) => !same(a[k], b[k]))) == 0;
    }
    return a === b;
}

function profile_fields(source) {
    let fields = {};
    for (let key in ["id", "auth_token", "private_key"])
        fields["warp_profile_" + key] = source["warp_profile_" + key] ?? null;
    if (source.amnezia_enabled == "1")
        for (let key in amnezia.ONE_SIDED_KEYS)
            fields["amnezia_" + key] = source["amnezia_" + key] ?? null;
    return fields;
}

if (core.FORKOP_VERSION != "2.0.0")
    exit(2);
if (ARGV[0] == "staged") {
    let staged = uci.cursor(ARGV[1], ARGV[2], ARGV[2]);
    let t = staged.get_all("forkop", ARGV[3]);
    if (t?.[".type"] != "tunnel" || t.kind != "warp" || t.section != ARGV[4])
        exit(3);
    print(sprintf("%J", profile_fields(t)));
    exit(0);
}
let cursor = uci.cursor();
connections.load();
let settings = cursor.get_all("forkop", "settings") ?? {};
let cfg = probes.config();
let runtime = common.read_json_file(settings.config_path ?? "/etc/sing-box/config.json") ?? {};
let running = probes.map_outbounds(runtime);
let rows = probes.inventory(cursor, cfg.watch);
let registration = connections.download_via_proxy_enabled(settings, "warp_profiles");
let reg_tag = registration ? probes.section_tag(connections.download_via_proxy_section(settings, "warp_profiles")) : null;
let plan = {
    Tunnels: [], Ports: {}, Cascades: {},
    Registration: registration, RegistrationReady: !registration,
    Primary: settings.latency_test_url || "https://www.gstatic.com/generate_204",
    Secondary: cfg.global.secondary_url ?? "https://cp.cloudflare.com/generate_204",
    PrimaryStatus: int(cfg.global.primary_status ?? 204),
    SecondaryStatus: int(cfg.global.secondary_status ?? 204),
    Timeout: int(cfg.global.timeout ?? 5),
    Interval: int(cfg.global.interval ?? 60),
    Threshold: int(cfg.global.threshold ?? 3)
};

function add(key, name, outbound) {
    let candidate = probes.binding(runtime, name, outbound);
    if (candidate != null)
        plan.Ports[key] = candidate;
}

if (running[constants.DIRECT_OUTBOUND_TAG]?.type == "direct")
    add("_direct", "direct", constants.DIRECT_OUTBOUND_TAG);
if (registration && running[reg_tag] != null) {
    add("_registration", "registration", reg_tag);
    let tag = constants.WARP_PROFILES_MIXED_INBOUND_TAG;
    let proxy = filter(runtime.inbounds ?? [], (i) => i.tag == tag && i.type == "mixed" &&
        i.listen == "127.0.0.1" && i.listen_port == constants.WARP_PROFILES_MIXED_INBOUND_PORT);
    let rules = filter(runtime.route?.rules ?? [], (r) => probes.route_matches(r, tag, reg_tag));
    plan.RegistrationReady = length(proxy) == 1 && length(rules) == 1;
}

for (let row in rows) {
    let source = row.source;
    let obfuscation = source.amnezia_enabled == "1";
    push(plan.Tunnels, {
        ID: row.id, Section: row.section, Tag: row.tag, Enabled: row.watched,
        Obfuscation: obfuscation, Licensed: trim(source.warp_profile_license_key ?? "") != "", Fields: profile_fields(source)
    });
    if (!row.watched || length(filter(rows, (other) => other.tag == row.tag)) != 1)
        continue;
    let wanted = connections.tunnel_endpoint(source);
    wanted.tag = row.tag;
    if (registration && wanted.profile != null)
        wanted.profile.detour = reg_tag;
    if (row.cascade != "") {
        wanted.detour = probes.section_tag(row.cascade);
        plan.Cascades[row.id] = true;
    }
    if (!same(wanted, running[row.tag]))
        continue;
    add(row.id, "t-" + row.id, row.tag);
    if (row.cascade != "" && running[wanted.detour] != null)
        add("_cascade_" + row.id, "c-" + row.id, wanted.detour);
}
print(sprintf("%J", plan));
