// SPDX-License-Identifier: GPL-2.0-or-later
let uci = require("uci");
let connections = require("config.connections");
let constants = require("singbox.constants");

function config() {
    let c = uci.cursor();
    let global = c.get_all("forkop_warp_recovery", "main") ?? {};
    let watch = {};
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
    return rows;
}

function route_matches(rule, tag, outbound) {
    return type(rule) == "object" && (rule.inbound == tag ||
        (type(rule.inbound) == "array" && length(rule.inbound) == 1 && rule.inbound[0] == tag)) &&
        rule.action == "route" && rule.outbound == outbound && length(keys(rule)) == 3;
}

return { config, inventory, route_matches, section_tag };
