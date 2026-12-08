// SPDX-License-Identifier: GPL-2.0-or-later
'use strict';
'require view';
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
	disabled: text('Monitoring disabled', 'Наблюдение выключено'),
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
	cascade: text('Upstream cascade unavailable', 'Вышестоящий каскад недоступен'),
	registration_route: text('Registration route unavailable', 'Маршрут регистрации недоступен'),
	warp_unreachable: text('The exit probe failed through WARP', 'Не удалось получить внешний адрес через WARP'),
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

const date = value => new Date(value * 1000).toLocaleString();
const count = n => text(n + ' of 5', n + ' из 5');

function details(entry) {
	const lines = [];
	if (entry.reason && reasons[entry.reason]) lines.push(reasons[entry.reason]);
	if (entry.failedAt) lines.push(text('Last failure ', 'Последняя ошибка ') + date(entry.failedAt));
	if (entry.lastProbe) lines.push(text('Last probe ', 'Последняя проба ') + date(entry.lastProbe));
	if (entry.lastSuccess) lines.push(text('Last successful probe ', 'Последняя успешная проба ') + date(entry.lastSuccess));
	if (entry.next) lines.push(text('Next check ', 'Следующая проверка ') + date(entry.next));
	if (entry.resolved) lines.push(text('Recovered ', 'Восстановлено ') + date(entry.resolved) + ' · ' + count(entry.resolvedAttempts));
	return lines.map(line => E('div', {}, [document.createTextNode(line)]));
}

return view.extend({
	handleSave: null,
	handleSaveApply: null,
	handleReset: null,
	load() {
		return Promise.all([
			read().catch(() => ({ items: {} })),
			writable('ubus', 'forkop-warp-recovery', 'watch').catch(() => false)
		]);
	},
	render([initial, canWrite]) {
		const feedback = E('p', { role: 'status' });
		const rows = E('div');
		const button = E('button', { type: 'button', class: 'btn cbi-button' }, [text('Check now', 'Проверить сейчас')]);
		button.addEventListener('click', () => {
			button.disabled = true;
			check().then(() => feedback.textContent = text('Check queued', 'Проверка в очереди'))
				.catch(() => feedback.textContent = text('Check unavailable', 'Проверка недоступна'))
				.finally(() => button.disabled = false);
		});
		const page = E('div', {}, [
			E('h2', {}, [text('Forkop WARP recovery', 'Автовосстановление WARP для Forkop')]),
			E('p', {}, [text('Five recovery attempts per Forkop section.', 'Пять попыток восстановления на секцию Forkop.')]),
			button, feedback, rows
		]);
		let saving = false;
		const draw = payload => {
			if (saving) return;
			const open = new Set(Array.from(rows.querySelectorAll('details[open]'), item => item.dataset.id));
			const entries = Object.values(payload.items || {}).sort((a, b) => a.tag.localeCompare(b.tag));
			if (!entries.length) {
				rows.replaceChildren(E('p', {}, [text('No WARP tunnels reported by the service.', 'Служба пока не обнаружила туннели WARP.')]));
				return;
			}
			rows.replaceChildren(...entries.map(entry => {
				const input = E('input', { type: 'checkbox' });
				input.checked = !!entry.enabled;
				input.disabled = !canWrite;
				input.addEventListener('change', async () => {
					saving = true;
					input.disabled = true;
					try {
						const result = await watch(entry.id, input.checked);
						if (!result.saved) throw new Error();
						feedback.textContent = text('Monitoring settings saved', 'Настройки наблюдения сохранены');
					} catch (_) {
						input.checked = !input.checked;
						feedback.textContent = text('Could not save setting', 'Не удалось сохранить настройку');
					} finally {
						input.disabled = !canWrite;
						saving = false;
					}
				});
				const title = (labels[entry.state] || labels.unknown) + ' · ' + count(entry.attempts);
				const disclosure = E('details', { 'data-id': entry.id }, [
					E('summary', {}, [document.createTextNode(title)]), ...details(entry)
				]);
				disclosure.open = open.has(entry.id);
				return E('div', { class: 'cbi-section' }, [
					E('h3', {}, [document.createTextNode(entry.tag)]),
					E('label', {}, [input, text(' Monitor this WARP tunnel', ' Наблюдать за этим туннелем WARP')]),
					disclosure
				]);
			}));
		};
		draw(initial);
		poll.add(() => {
			if (page.isConnected) return read().then(draw).catch(() => {});
		}, 5);
		return page;
	}
});
