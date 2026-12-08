#!/usr/bin/env node
// SPDX-License-Identifier: GPL-2.0-or-later
import { execFileSync } from 'node:child_process';
import { readFileSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';

const forkop = process.argv[2];
const revision = '9544f3de09c62c935e1147147136234594d04f02';
if (!forkop || execFileSync('git', ['-C', forkop, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim() !== revision)
	throw new Error('Forkop 2.0.0 source checkout at ' + revision + ' is required');

function patch(path, edits) {
	const file = resolve(forkop, path);
	const original = execFileSync('git', ['-C', forkop, 'show', 'HEAD:' + path], { encoding: 'utf8', maxBuffer: 8 * 1024 * 1024 });
	let result = original;
	for (const [needle, replacement] of edits) {
		if (!result.includes(needle) || result.indexOf(needle) !== result.lastIndexOf(needle))
			throw new Error('Unexpected patch context in ' + path);
		result = result.replace(needle, replacement);
	}
	const current = readFileSync(file, 'utf8').replace(/\r\n/g, '\n');
	if (current !== original && current !== result)
		throw new Error('Local edits in ' + path);
	if (current !== result) writeFileSync(file, result);
}

patch('forkop/files/usr/lib/singbox/generator.uc', [
	['    assert_unique_outbound_tags(config);', `    let recovery_path = "/usr/share/forkop-warp-recovery/probes.uc";
    if (require("fs").stat(recovery_path))
        loadfile(recovery_path)().bind(config, require("uci").cursor(), settings);

    assert_unique_outbound_tags(config);`],
]);

patch('luci-app-forkop/htdocs/luci-static/resources/view/forkop/main.js', [
	['"require ui";', `"require ui";

let forkopRecoveryModule;
function forkopRecoveryWidget(method, id) {
  const holder = E("div");
  if (!forkopRecoveryModule)
    forkopRecoveryModule = L.require("forkop.warp-recovery").catch(() => null);
  forkopRecoveryModule.then((module) => {
    if (module) holder.replaceChildren(module[method](id));
  });
  return holder;
}`],
	[`          ...latency ? [latency] : []
        ])
      ]
    );
  }
  const metadataNodes`, `          ...latency ? [latency] : []
        ]),
        ...outbound.type === "WARP" ? [forkopRecoveryWidget("card", outbound.code)] : []
      ]
    );
  }
  const metadataNodes`],
	['  keepWarpGenerateButtonCurrent(warpGenerateButton);', `  keepWarpGenerateButtonCurrent(warpGenerateButton);
  if (!context.adding) {
    const recoveryToggle = itemSection.option(form.DummyValue, "_warp_recovery",
      /^ru\\b/i.test(document.documentElement.lang || navigator.language || "") ?
        "Автовосстановление WARP" : "WARP auto-recovery");
    recoveryToggle.depends("tunnel_type", "warp");
    recoveryToggle.renderWidget = () => forkopRecoveryWidget("toggle", tunnelId);
  }`]
]);
