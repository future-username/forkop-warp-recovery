// SPDX-License-Identifier: GPL-2.0-or-later
'use strict';
'require baseclass';
'require poll';
'require rpc';

const read = rpc.declare({ object: 'forkop-warp-recovery', method: 'status' });
const check = rpc.declare({ object: 'forkop-warp-recovery', method: 'check' });
const watch = rpc.declare({ object: 'forkop-warp-recovery', method: 'watch', params: ['id', 'enabled'] });
const writable = rpc.declare({
	object: 'session', method: 'access', params: ['scope', 'object', 'function'], expect: { access: false }
});
const ru = /^ru\b/i.test(document.documentElement.lang || navigator.language || '');
const text = (en, russian) => ru ? russian : en;
const labels = {
	unknown: text('No data', 'Нет данных'),
	waiting: text('Waiting', 'Ожидание'),
	failed: text('WARP is unreachable', 'WARP недоступен'),
	healthy: text('WARP is reachable', 'WARP доступен'),
	exhausted: text('Attempt limit reached', 'Лимит исчерпан'),
	paused: text('Recovery paused', 'Восстановление приостановлено'),
	recovering: text('Recovery attempt', 'Попытка восстановления')
};
const reasons = {
	router_read: text('Forkop configuration is unavailable or incompatible', 'Конфигурация Forkop недоступна или несовместима'),
	no_binding: text('The WARP probe route could not be verified', 'Привязка пробы к WARP не подтверждена'),
	no_control: text('The control route is unavailable', 'Контрольный маршрут недоступен'),
	probe_settings: text('Check the HTTPS targets and expected status codes', 'Проверьте адреса HTTPS и ожидаемые коды ответа'),
	wan_or_dns: text('WAN or DNS unavailable', 'WAN или DNS недоступны'),
	test_site: text('A test site failed on the control route', 'Тестовый сайт не отвечает по контрольному маршруту'),
	cascade: text('Upstream cascade unavailable', 'Вышестоящий каскад недоступен'),
	registration_route: text('Registration route unavailable', 'Маршрут регистрации недоступен'),
	warp_unreachable: text('Both WARP probes failed', 'Обе пробы через WARP завершились ошибкой'),
	license_unverified: text('WARP+ license binding could not be verified', 'Привязка лицензии WARP+ не подтверждена'),
	config_conflict: text('Forkop settings changed during recovery', 'Настройки Forkop изменились во время восстановления'),
	config_write: text('Could not write Forkop settings', 'Не удалось записать настройки Forkop'),
	journal: text('The recovery journal could not be read or saved', 'Журнал восстановления повреждён или недоступен для записи'),
	generation: text('Profile generation failed', 'Ошибка генерации профиля'),
	invalid_profile: text('Incomplete or invalid profile', 'Неполный или некорректный профиль'),
	obfuscation: text('Obfuscation parameter generation failed', 'Ошибка генерации параметров обфускации'),
	authorization: text('Cloudflare declined authorization', 'Cloudflare отклонил авторизацию'),
	rate_limit: text('Cloudflare rate limited the request', 'Cloudflare ограничил частоту запросов'),
	verification_or_apply: text('Apply or verification failed. Original settings restored.', 'Ошибка применения или проверки. Исходные настройки восстановлены.'),
	rollback_conflict_or_failed: text('Rollback requires attention', 'Откат требует ручной проверки'),
	interrupted: text('Previous attempt was interrupted', 'Предыдущая попытка прервана')
};

let items = {};
let pending;
const date = value => new Date(value * 1000).toLocaleString();
const count = n => text(n + ' of 5', n + ' из 5');

function refresh() {
	if (!pending)
		pending = read().then(payload => {
			items = payload.items || {};
		}).catch(() => {
			items = {};
		}).finally(() => {
			pending = null;
			document.querySelectorAll('[data-forkop-warp-tag]').forEach(draw);
		});
	return pending;
}

function draw(node) {
	const entry = Object.values(items).find(item => item.tag === node.dataset.forkopWarpTag);
	if (!entry || !entry.enabled) {
		node.hidden = true;
		return;
	}
	node.hidden = false;
	// Keep details open while polling.
	const wasOpen = node.querySelector('details')?.open;
	const details = E('details');
	details.open = !!wasOpen;
	const title = (labels[entry.state] || labels.unknown) + ' · ' + count(entry.attempts) +
		(entry.millis ? ' · ' + entry.millis + ' ' + text('ms', 'мс') : '');
	details.append(E('summary', {}, [document.createTextNode(title)]));
	const lines = [];
	if (entry.reason && reasons[entry.reason]) lines.push(reasons[entry.reason]);
	if (entry.failedAt) lines.push(text('Last failure ', 'Последняя ошибка ') + date(entry.failedAt));
	if (entry.lastProbe) lines.push(text('Last probe ', 'Последняя проба ') + date(entry.lastProbe));
	if (entry.lastSuccess) lines.push(text('Last successful probe ', 'Последняя успешная проба ') + date(entry.lastSuccess));
	if (entry.next) lines.push(text('Next check ', 'Следующая проверка ') + date(entry.next));
	if (entry.resolved) lines.push(text('Recovered ', 'Восстановлено ') + date(entry.resolved) + ' · ' + count(entry.resolvedAttempts));
	for (const line of lines)
		details.append(E('div', {}, [document.createTextNode(line)]));
	const feedback = E('span', { 'role': 'status' });
	const button = E('button', { type: 'button', class: 'btn cbi-button' }, [text('Check now', 'Проверить сейчас')]);
	button.addEventListener('click', () => {
		button.disabled = true;
		check().then(() => feedback.textContent = text('Check queued', 'Проверка в очереди'))
			.catch(() => feedback.textContent = text('Check unavailable', 'Проверка недоступна'))
			.finally(() => button.disabled = false);
	});
	details.append(button, feedback);
	node.replaceChildren(details);
}

poll.add(() => {
	if (document.querySelector('[data-forkop-warp-tag]'))
		return refresh();
}, 5);

return baseclass.extend({
	card(tag) {
		const node = E('div', { 'data-forkop-warp-tag': tag });
		node.addEventListener('click', event => event.stopPropagation());
		draw(node);
		return node;
	},
	toggle(id) {
		const input = E('input', { type: 'checkbox', disabled: true });
		const feedback = E('span', { role: 'status' });
		refresh().then(() => {
			const current = items[id];
			if (current) input.checked = !!current.enabled;
			return writable('ubus', 'forkop-warp-recovery', 'watch')
				.then(access => input.disabled = !access || !current);
		}).catch(() => {});
		input.addEventListener('change', () => {
			const enabled = input.checked;
			input.disabled = true;
			watch(id, enabled).then(result => {
				if (!result.saved) throw new Error();
				feedback.textContent = text('Saved. Forkop will reload.', 'Сохранено. Forkop применит настройки.');
			}).catch(() => {
				input.checked = !enabled;
				feedback.textContent = text('Could not save setting', 'Не удалось сохранить настройку');
			}).finally(() => input.disabled = false);
		});
		return E('div', {}, [
			E('label', {}, [input, text(' Enable. Five attempts per section.', ' Включить. Пять попыток на секцию.')]),
			feedback
		]);
	}
});
