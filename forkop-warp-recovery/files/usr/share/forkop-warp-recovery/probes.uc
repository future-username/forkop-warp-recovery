// SPDX-License-Identifier: GPL-2.0-or-later
// Loaded by the Forkop 2.0.0 generator after the ordinary rules.
let fs = require("fs");
let uci = require("uci");
let connections = require("config.connections");
let constants = require("singbox.constants");

const PREFIX = "forkop-warp-recovery-";

function config() {
    let c = uci.cursor();
    let global = {};
    let watch = {};
    c.foreach("forkop_warp_recovery", "recovery", (s) => {
        if (s[".name"] == "main")
            global = s;
    });
    c.foreach("forkop_warp_recovery", "watch", (s) => {
        if (s.enabled == "1")
            watch[s[".name"]] = true;
    });
    return { global, watch };
}

function id_ok(id) {
    return match(id ?? "", /^[A-Za-z0-9_][A-Za-z0-9_-]{0,62}$/) != null;
}

function section_tag(id) {
    return constants.outbound_tag(connections.section_display_name(id));
}

function inventory(cursor, watch) {
    let rows = [];
    cursor.foreach("forkop", "section", (section) => {
        if (section[".anonymous"] || !id_ok(section[".name"]))
            return;
        let items = connections.tunnel_items(section);
        for (let i = 0; i < length(items); i++) {
            let t = items[i];
            let id = t[".name"];
            if (t.kind != "warp" || t[".anonymous"] || !id_ok(id))
                continue;
            push(rows, {
                id,
                section: section[".name"],
                tag: constants.child_tag(connections.section_display_name(section), connections.tunnel_display_name(t, i + 1)),
                watched: watch[id] == true,
                source: t,
                cascade: connections.cascade_section(t)
            });
        }
    });
    sort(rows, (a, b) => a.id == b.id ? 0 : (a.id < b.id ? -1 : 1));
    return rows;
}

function random_token() {
    let f = fs.open("/dev/urandom", "r");
    if (!f)
        return null;
    let raw = f.read(24);
    f.close();
    return length(raw) == 24 ? hexenc(raw) : null;
}

function map_outbounds(runtime) {
    let out = {};
    for (let item in (runtime.outbounds ?? []))
        out[item.tag] = item;
    for (let item in (runtime.endpoints ?? []))
        out[item.tag] = item;
    return out;
}

function bind(runtime, cursor, settings) {
    let cfg = config();
    if (!length(keys(cfg.watch)))
        return;
    let port = int(cfg.global.port_base ?? 47000);
    if (port < 1024 || port > 65390)
        return;
    let outbounds = map_outbounds(runtime);
    let routes = {};
    let count = 0;
    for (let row in inventory(cursor, cfg.watch)) {
        if (!row.watched || outbounds[row.tag]?.type != "warp" || count >= 64)
            continue;
        routes["t-" + row.id] = row.tag;
        if (row.cascade != "" && outbounds[section_tag(row.cascade)] != null)
            routes["c-" + row.id] = section_tag(row.cascade);
        count++;
    }
    if (count == 0)
        return;
    routes.direct = constants.DIRECT_OUTBOUND_TAG;
    if (connections.download_via_proxy_enabled(settings, "warp_profiles")) {
        let tag = section_tag(connections.download_via_proxy_section(settings, "warp_profiles"));
        if (outbounds[tag] != null)
            routes.registration = tag;
    }
    let password = random_token();
    if (password == null)
        return;
    for (let name, outbound in routes) {
        let tag = PREFIX + name;
        push(runtime.inbounds, { type: "socks", tag, listen: "127.0.0.1",
            listen_port: port++, users: [{ username: "recovery", password }] });
        unshift(runtime.route.rules, { inbound: tag, action: "route", outbound });
    }
}

function route_matches(rule, tag, outbound) {
    return type(rule) == "object" && (rule.inbound == tag ||
        (type(rule.inbound) == "array" && length(rule.inbound) == 1 && rule.inbound[0] == tag)) &&
        rule.action == "route" && rule.outbound == outbound && length(keys(rule)) == 3;
}

function binding(runtime, name, outbound) {
    let tag = PREFIX + name;
    let inbound = filter(runtime.inbounds ?? [], (i) => i.tag == tag);
    if (length(inbound) != 1)
        return null;
    let i = inbound[0];
    if (i.type != "socks" || i.listen != "127.0.0.1" || length(i.users) != 1 || i.users[0].username != "recovery")
        return null;
    // The generator prepends these rules, so an ordinary route cannot win.
    for (let rule in (runtime.route?.rules ?? [])) {
        let name = type(rule.inbound) == "array" ? rule.inbound[0] : rule.inbound;
        if (substr(name ?? "", 0, length(PREFIX)) != PREFIX)
            return null;
        if (route_matches(rule, tag, outbound))
            return { Port: i.listen_port, Password: i.users[0].password };
    }
    return null;
}

return { bind, binding, config, inventory, map_outbounds, route_matches, section_tag };
