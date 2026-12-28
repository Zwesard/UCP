'use strict';
/* Update Checker — интерфейс. Работает через локальный API (см. server.go). */
const TOKEN = document.querySelector('meta[name=token]').content;
const VERSION = document.querySelector('meta[name=version]').content;
const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => [...r.querySelectorAll(s)];
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

async function api(path, body, method) {
  const m = method || (body === undefined ? 'GET' : 'POST');
  const r = await fetch(path, { method: m, headers: { 'X-Token': TOKEN, 'Content-Type': 'application/json' }, body: m === 'GET' ? undefined : JSON.stringify(body || {}) });
  let j; try { j = await r.json(); } catch { j = { ok: false, error: 'Ошибка ответа сервера (' + r.status + ')' }; }
  if (j.ok === false) throw new Error(j.error || 'Ошибка');
  return j;
}
async function act(path, body) { try { return await api(path, body === undefined ? {} : body); } catch (e) { toast(e.message, true); return null; } }
function toast(text, bad) {
  const t = document.createElement('div'); t.className = 'toast' + (bad ? ' err' : ''); t.textContent = text;
  $('#toasts').appendChild(t); setTimeout(() => t.remove(), bad ? 6500 : 3800);
}

/* ---------------------------------------------------------------- состояние */
let S = null, tab = 'overview', prevTask = null, scanTimer = null, prevFailed = new Set();
const U = {
  programs: { sort: null, dir: 1, checked: new Set(), sel: new Set(), anchor: null, q: '', view: 'all', src: 'all' },
  drivers: { sort: null, dir: 1, checked: new Set(), sel: new Set(), anchor: null, q: '', view: 'all' },
  history: { sel: null, q: '' },
};
const ORD = { missing: -1, update: 0, pinned: 1, ok: 2, unknown: 3 };
const ordKey = x => (x.missing && !x.pinned ? -1 : ORD[eff(x)]);   // устройства без драйвера — самыми первыми
const RISK_ORD = { high: 0, mid: 1, low: 2 };
const RISK_RU = { high: 'Высокий', mid: 'Средний', low: 'Низкий' };
const SRC_RU = { winget: 'winget', msstore: 'Microsoft Store', choco: 'Chocolatey', scoop: 'Scoop', '': '—' };
const VERIFY_RU = { verified: 'Подтверждена', pending: 'Ожидает перезагрузки', mismatch: 'Версия отличается', unknown: 'Не подтверждена' };
const eff = x => (x.pinned ? 'pinned' : x.status);
const riskPill = r => `<span class="pill ${r}"><span class="dot"></span>${RISK_RU[r].toUpperCase()}</span>`;
const fmtBytes = n => !n ? '—' : n > 1 << 30 ? (n / (1 << 30)).toFixed(1) + ' ГБ' : n > 1 << 20 ? Math.round(n / (1 << 20)) + ' МБ' : Math.round(n / 1024) + ' КБ';

function statusPill(x, drv) {
  const e = eff(x);
  if (drv && x.missing && !x.pinned) return x.status === 'update' ? '<span class="pill update">ДРАЙВЕР НАЙДЕН</span>' : '<span class="pill fail">НЕТ ДРАЙВЕРА</span>';
  if (!drv && x.failed && e === 'update') return '<span class="pill manual">ОБНОВИТЬ ВРУЧНУЮ</span>';
  if (e === 'pinned') return `<span class="pill pinned">${drv ? 'НЕ ОБНОВЛЯТЬ' : 'ЗАКРЕПЛЕНА'}</span>` + (x.status === 'update' ? ` <span class="muted">(есть ${esc(x.available)})</span>` : '');
  if (e === 'update') return '<span class="pill update">ЕСТЬ ОБНОВЛЕНИЕ</span>';
  if (e === 'ok') return `<span class="pill ok">${drv ? 'ОБНОВЛЕНИЙ НЕТ' : 'АКТУАЛЬНА'}</span>`;
  return '<span class="pill unknown">НЕТ В БАЗАХ</span>';
}

/* ---------------------------------------------------------------- колонки */
const COLS = {
  programs: [
    { k: 'chk', w: '44px' }, { k: 'name', t: 'Программа', w: '33%' }, { k: 'version', t: 'Установлена', w: '13%' },
    { k: 'available', t: 'Доступна', w: '13%' }, { k: 'source', t: 'Источник', w: '15%' }, { k: 'status', t: 'Статус', w: '26%' }],
  drivers: [
    { k: 'chk', w: '44px' }, { k: 'name', t: 'Устройство', w: '28%' }, { k: 'cls', t: 'Класс', w: '10%' }, { k: 'version', t: 'Установлен', w: '13%' },
    { k: 'date', t: 'Дата', w: '9%' }, { k: 'available', t: 'Доступен', w: '13%' }, { k: 'risk', t: 'Риск', w: '10%' }, { k: 'status', t: 'Статус', w: '17%' }],
  history: [
    { k: 'time', t: 'Дата', w: '14%' }, { k: 'name', t: 'Программа / устройство', w: '30%' }, { k: 'kind', t: 'Тип', w: '10%' },
    { k: 'action', t: 'Действие', w: '12%' }, { k: 'from', t: 'Было', w: '11%' }, { k: 'to', t: 'Стало', w: '11%' }, { k: 'ok', t: 'Результат', w: '12%' }],
};

function rows() {
  const u = U[tab];
  if (!S) return [];
  if (tab === 'history') {
    const q = u.q.toLowerCase();
    return S.history.filter(h => !q || h.name.toLowerCase().includes(q));
  }
  let list = (tab === 'programs' ? S.programs : S.drivers).slice();
  const q = u.q.toLowerCase();
  list = list.filter(x => {
    if (q && !x.name.toLowerCase().includes(q) && !(x.cls || '').toLowerCase().includes(q) && !(x.manufacturer || '').toLowerCase().includes(q)) return false;
    const e = eff(x);
    if (u.view === 'update' && e !== 'update') return false;
    if (u.view === 'ok' && e !== 'ok') return false;
    if (u.view === 'pinned' && e !== 'pinned') return false;
    if (u.view === 'unknown' && e !== 'unknown') return false;
    if (u.view === 'high' && x.risk !== 'high') return false;
    if (u.view === 'missing' && !x.missing) return false;
    if (tab === 'programs' && u.src !== 'all' && x.source !== u.src) return false;
    return true;
  });
  const key = {
    name: x => x.name.toLowerCase(), version: x => x.version, available: x => x.available, source: x => SRC_RU[x.source] || '',
    status: x => ordKey(x), cls: x => (x.cls || '').toLowerCase(), date: x => x.date, risk: x => RISK_ORD[x.risk],
  };
  if (u.sort) { const f = key[u.sort]; list.sort((a, b) => (f(a) > f(b) ? 1 : f(a) < f(b) ? -1 : 0) * u.dir); }
  else list.sort((a, b) => (ordKey(a) - ordKey(b)) || a.name.toLowerCase().localeCompare(b.name.toLowerCase()));  // сначала — что нужно обновить
  return list;
}
const keyOf = x => (tab === 'history' ? String(x.index) : x.key);

/* ---------------------------------------------------------------- отрисовка */
function renderAll() {
  if (!S) return;
  renderHero();
  if (tab === 'overview') renderOverview();
  else { renderTable(); renderDetails(); }
  renderBottom(); updateToolbarState();
}

const overviewIcon = kind => {
  const paths = {
    programs: '<rect x="3" y="4" width="18" height="14" rx="3"/><path d="M8 21h8M12 18v3"/>',
    drivers: '<rect x="6" y="6" width="12" height="12" rx="2"/><path d="M9 2v4m6-4v4M9 18v4m6-4v4M2 9h4m-4 6h4m12-6h4m-4 6h4"/>',
    plan: '<path d="M7 3h8l4 4v14H5V3h2Zm7 0v5h5M8 12h8m-8 4h6"/>',
  };
  return `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${paths[kind]}</svg>`;
};

function renderOverview() {
  const P = S.programs, D = S.drivers;
  const pc = P.filter(x => x.updatable).length, dc = D.filter(x => x.updatable).length;
  const high = D.filter(x => x.updatable && x.risk === 'high').length;
  const total = pc + dc, busy = !!S.task;
  const card = (kind, title, count, available, checked, extra) => `<article class="overview-card">
    <div class="overview-card-top"><span class="overview-icon ${kind}">${overviewIcon(kind)}</span><span class="overview-count">${count} в списке</span></div>
    <h2>${title}</h2><div class="overview-number">${available}<span> обновлений</span></div>
    <p>${extra || 'Доступные версии готовы к просмотру.'}</p>
    <div class="overview-actions"><button class="neo" data-go="${kind}">Открыть список</button>
    <button class="text-action" data-scan="${kind}" ${busy ? 'disabled' : ''}>Проверить</button></div>
    <div class="overview-date">Последняя проверка · ${esc(checked || 'ещё не проводилась')}</div></article>`;
  const recent = S.history.slice(0, 3);
  $('#overview-content').innerHTML = `<div class="overview-heading"><div><div class="eyebrow">ПАНЕЛЬ УПРАВЛЕНИЯ</div>
    <h1>Обзор обновлений</h1><p>Состояние программ и драйверов на этом компьютере.</p></div></div>
    <section class="overview-feature"><div><div class="eyebrow">ПЛАН ОБНОВЛЕНИЙ</div>
      <h2>${busy ? 'Выполняется операция' : total ? 'Доступны обновления' : 'Нет доступных обновлений'}</h2>
      <p>${busy ? esc(S.task.title) : total ? 'Просмотрите версии, источники и риски перед установкой.' : 'Проверьте списки, чтобы найти новые версии.'}</p>
      <button class="neo primary" data-act="all" ${busy || !total ? 'disabled' : ''}>${overviewIcon('plan')} Составить план</button></div>
      <div class="feature-total"><strong>${total}</strong><span>доступно</span></div></section>
    <div class="overview-cards">${card('programs', 'Программы', P.length, pc, S.cache_time, 'Источники и закрепления доступны в списке.')}
      ${card('drivers', 'Драйверы', D.length, dc, S.drv_cache_time, high ? 'Критичных обновлений · ' + high : 'Критичных обновлений в списке нет.')}</div>
    <section class="overview-recent"><div class="recent-head"><h2>Последние операции</h2><button class="text-action" data-go="history">Вся история →</button></div>
      ${recent.length ? recent.map(h => `<div class="recent-row"><span><b>${esc(h.name)}</b><small>${esc(h.time)}</small></span><span class="pill ${h.ok ? 'good' : 'fail'}">${h.ok ? 'Выполнено' : 'Ошибка'}</span></div>`).join('') : '<p>Здесь появятся результаты обновлений.</p>'}</section>`;
}

function renderHero() {
  const st = S.status, busy = !!S.task;
  const el = $('#hero-status'); el.textContent = st.text; el.className = 'hero-status ' + (busy ? 'busy' : st.kind);
  const ab = $('#admin-badge'); ab.textContent = S.admin ? 'АДМИНИСТРАТОР' : 'БЕЗ ПРАВ АДМИНИСТРАТОРА'; ab.className = 'badge' + (S.admin ? '' : ' off');
  const w = $('#admin-warn');
  if (!S.admin) { w.classList.remove('hidden'); w.innerHTML = '<span>⚠ Запущено без прав администратора — установщики могут зависать на запросе UAC.</span><button class="neo mini" id="btn-admin">ПЕРЕЗАПУСТИТЬ ОТ АДМИНИСТРАТОРА</button>'; }
  else w.classList.add('hidden');
  $('#btn-stop').classList.toggle('hidden', !(S.task && S.task.cancelable));

  const P = S.programs, D = S.drivers, H = S.history;
  const cnt = a => a.filter(x => x.updatable).length;
  let tiles, meta;
  if (tab === 'overview') {
    tiles = [];
    meta = 'Последняя проверка программ · ' + (S.cache_time || '—');
  } else if (tab === 'programs') {
    tiles = [['Программ', P.length, ''], ['Есть обновления', cnt(P), cnt(P) ? 'hot' : ''], ['Закреплено', P.filter(x => x.pinned).length, 'pin']];
    const man = P.filter(x => x.updatable && x.failed).length;
    meta = `Программ: ${P.length}  ·  обновлений: ${cnt(P)}` + (man ? `  ·  вручную: ${man}` : '') + `  ·  последняя проверка: ${S.cache_time || '—'}`;
  } else if (tab === 'drivers') {
    const miss = D.filter(x => x.missing).length;
    tiles = [['Драйверов', D.length, ''], ['Есть обновления', cnt(D), cnt(D) ? 'hot' : ''], ['Без драйвера', miss, miss ? 'bad' : '']];
    meta = `Драйверов: ${D.length}  ·  обновлений: ${cnt(D)}  ·  без драйвера: ${miss}  ·  не обновлять: ${D.filter(x => x.pinned).length}  ·  источник: ${S.settings.drivers.catalog ? 'Центр обновления Windows + Каталог Майкрософт' : 'Центр обновления Windows'} (WHQL)  ·  проверка: ${S.drv_cache_time || '—'}`;
  } else {
    const ok = H.filter(h => h.ok).length;
    tiles = [['Записей', H.length, ''], ['Успешных', ok, 'hot'], ['Ошибок', H.length - ok, H.length - ok ? 'bad' : '']];
    meta = 'Клик по записи показывает её лог в журнале; ошибка подсвечивается.';
  }
  $('#stats').innerHTML = tiles.map(t => `<div class="stat ${t[2]}"><div class="n">${t[1]}</div><div class="c">${t[0]}</div></div>`).join('');
  $('#hero-meta').textContent = meta;
}

function renderBottom() {
  const bar = $('#pbar'), fill = $('#pfill'), p = S.progress;
  bar.classList.toggle('indet', !!S.task && !p.total);
  fill.style.width = S.task && p.total ? Math.round(p.done / p.total * 100) + '%' : '0';
  let text;
  if (S.task) text = p.text || S.task.title;
  else if (tab === 'programs') { const n = S.programs.filter(x => x.updatable).length; text = n ? `Найдено обновлений: ${n}. Отметьте нужные ☑ и нажмите «Обновить отмеченные».` : 'Обновлений не найдено.'; }
  else if (tab === 'drivers') { const n = S.drivers.filter(x => x.updatable).length, m = S.drivers.filter(x => x.missing).length; text = m ? `Устройств без драйвера: ${m}. Выберите устройство — в описании подсказки по поиску драйвера.` : !S.wu_ok ? 'Центр обновления Windows недоступен — подробности в журнале.' : n ? `Драйверов с обновлениями: ${n}. Критичные (красные) отмечайте вручную.` : 'Обновлений драйверов не найдено.'; }
  else if (tab === 'overview') text = 'Обзор обновлений';
  else text = 'Выберите запись, чтобы увидеть её лог; «Откатить» вернёт прежнюю версию.';
  $('#bstatus').textContent = text;
}

function renderTable() {
  const pane = $('#table-pane'), top = pane.scrollTop, u = U[tab], cols = COLS[tab], list = rows();
  const upd = (tab === 'history' ? [] : (tab === 'programs' ? S.programs : S.drivers).filter(x => x.updatable));
  const allOn = upd.length && upd.every(x => u.checked.has(x.key));
  $('#grid').innerHTML = '<colgroup>' + cols.map(c => `<col style="width:${c.w}">`).join('') + '</colgroup><thead><tr>' +
    cols.map(c => c.k === 'chk' ? `<th class="chk" data-k="chk" title="Отметить все обновления"><span class="cb ${allOn ? 'on' : ''}"></span></th>`
      : `<th data-k="${c.k}" class="${u.sort === c.k ? 'sorted' : ''}">${c.t}${u.sort === c.k ? (u.dir > 0 ? ' ▲' : ' ▼') : ''}</th>`).join('') + '</tr></thead><tbody>' +
    list.map(x => rowHtml(x, u)).join('') + '</tbody>';
  const empty = $('#empty');
  if (!list.length) {
    empty.classList.remove('hidden');
    empty.textContent = !(tab === 'history' ? S.history : tab === 'programs' ? S.programs : S.drivers).length
      ? (tab === 'history' ? 'История пуста — здесь появятся все обновления и откаты.' : 'Список пуст. Нажмите «Проверить».') : 'Ничего не найдено по текущему фильтру.';
  } else empty.classList.add('hidden');
  pane.scrollTop = top;
}

function rowHtml(x, u) {
  if (tab === 'history') {
    const sel = u.sel === x.index;
    return `<tr data-key="${x.index}" class="${sel ? 'sel' : ''} ${x.ok ? '' : 's-bad'}"><td>${esc(x.time)}</td><td>${esc(x.name)}</td>` +
      `<td class="muted">${x.kind === 'driver' ? 'Драйвер' : 'Программа'}</td><td>${x.action === 'rollback' ? 'Откат' : 'Обновление'}</td>` +
      `<td class="muted">${esc(x.from)}</td><td>${esc(x.to)}</td><td>${x.ok ? '<span class="pill good">УСПЕШНО</span>' : '<span class="pill fail">ОШИБКА</span>'}</td></tr>`;
  }
  const e = eff(x), sel = u.sel.has(x.key), on = u.checked.has(x.key);
  const cb = x.updatable ? `<span class="cb ${on ? 'on' : ''}"></span>` : '';
  const cls = `s-${e} ${tab === 'drivers' ? 'r-' + x.risk : ''} ${x.failed ? 's-failed' : ''} ${x.missing ? 'm-miss' : ''} ${sel ? 'sel' : ''}`;
  if (tab === 'programs')
    return `<tr data-key="${x.key}" class="${cls}"><td class="chk">${cb}</td><td title="${esc(x.name)}">${esc(x.name)}</td><td class="muted">${esc(x.version)}</td>` +
      `<td class="avail">${esc(x.available)}</td><td>${x.source ? `<span class="pill src">${esc(SRC_RU[x.source])}</span>` : '<span class="dim">—</span>'}</td><td>${statusPill(x)}</td></tr>`;
  return `<tr data-key="${x.key}" class="${cls}"><td class="chk">${cb}</td><td title="${esc(x.name)}">${esc(x.name)}</td><td class="muted">${esc(x.cls)}</td>` +
    `<td class="muted">${esc(x.version)}</td><td class="muted">${esc(x.date)}</td><td class="avail">${esc(x.available)}</td><td>${riskPill(x.risk)}</td><td>${statusPill(x, true)}</td></tr>`;
}

/* ------------------------------------------------- описание и характеристики */
const kv = pairs => '<dl class="kv">' + pairs.filter(p => p[1] !== undefined).map(p => `<dt>${p[0]}</dt><dd>${p[1] === '' ? '<span class="dim">—</span>' : p[1]}</dd>`).join('') + '</dl>';
const card = (t, inner) => `<div class="dcard"><h4>${t}</h4>${inner}</div>`;

function renderDetails() {
  const el = $('#details'), u = U[tab];
  let html = '';
  if (tab === 'history') {
    const h = S.history.find(x => x.index === u.sel);
    if (!h) html = '<div class="d-empty">Выберите запись в таблице — её лог откроется в журнале ниже, а ошибка будет подсвечена.</div>';
    else html = `<div class="d-head"><span class="d-title">${esc(h.name)}</span>${h.ok ? '<span class="pill good">УСПЕШНО</span>' : '<span class="pill fail">ОШИБКА</span>'}</div><div class="d-grid">` +
      card('ЗАПИСЬ', kv([['Дата', esc(h.time)], ['Тип', h.kind === 'driver' ? 'Драйвер' : 'Программа'], ['Действие', h.action === 'rollback' ? 'Откат' : 'Обновление']])) +
      card('ВЕРСИИ', kv([['Было', esc(h.from)], ['Ожидалось', esc(h.to)], ['Проверка', esc(VERIFY_RU[h.verification] || 'Нет данных')], ['Обнаружено', esc(h.observed)], ['Перезагрузка', h.reboot ? 'Требуется' : '—'], ['Результат', h.ok ? 'Установщик завершён' : 'Завершено с ошибкой']])) +
      card('ЛОГ И ОТКАТ', `<div class="advice">${h.has_log ? 'Лог записи открыт в журнале ниже' + (h.ok ? '.' : ' — строка с ошибкой подсвечена.') : 'Для этой записи лог не сохранился.'}` +
        (h.kind === 'driver' && h.action === 'update' && h.ok ? `<br>Резервная копия драйвера: ${h.backup ? 'есть' : 'нет (встроенный драйвер)'}.` : '') +
        (h.ok && h.action === 'update' ? '<br>Кнопка «Откатить» вернёт прежнюю версию.' : '') + '</div>') + '</div>';
  } else {
    const x = (tab === 'programs' ? S.programs : S.drivers).find(y => y.key === u.anchor);
    if (!x) html = `<div class="d-empty">Выберите ${tab === 'programs' ? 'программу' : 'драйвер'} в таблице, чтобы увидеть характеристики и описание.</div>`;
    else if (tab === 'programs') {
      const cmd = x.updatable ? ({ winget: 'winget upgrade --id ' + x.id, msstore: 'winget upgrade --id ' + x.id + ' --source msstore', choco: 'choco upgrade ' + x.id, scoop: 'scoop update ' + x.id }[x.source] || '') : '';
      let note = x.pinned ? 'Версия закреплена: программа пропускается при обновлении, пока вы не снимете закрепление.'
        : x.failed && x.status === 'update' ? `<b style="color:var(--risk-mid)">Автоматическое обновление не удалось.</b><br>${esc(FAIL_TXT[x.failed] || FAIL_TXT.error)}${x.fail_code ? ' <span class="muted">(код ' + esc(x.fail_code) + ')</span>' : ''}<br><span class="muted">Программа уже пробовала: обновление «на месте» → установку поверх (winget install) → обходной путь (скачать установщик и запустить самой) → другие источники.</span><br>Что делать: ${x.fail_path ? '<button class="linkbtn" data-act="pdl" data-free="1">📂 открыть папку с установщиком</button> · ' : ''}<button class="linkbtn" data-act="pweb" data-free="1">🌐 найти установщик</button> · <button class="linkbtn" data-act="pretry">↻ повторить попытку</button>`
        : x.status === 'update' ? 'Доступна новая версия. Отметьте программу ☑ и нажмите «Обновить отмеченные».' + (cmd ? `<br><span class="muted">Команда: ${esc(cmd)}</span>` : '') + (x.alts && x.alts.length ? `<br><span class="muted">Запасные источники: ${esc(x.alts.map(a => SRC_RU[a.source] + ' ' + a.available).join(', '))}</span>` : '')
          : x.status === 'ok' ? 'Установлена актуальная версия.' : 'Программа не найдена в winget / Chocolatey / Scoop — автоматически проверить обновления нельзя.';
      html = `<div class="d-head"><span class="d-title">${esc(x.name)}</span>${statusPill(x)}${x.source ? `<span class="pill src">${esc(SRC_RU[x.source])}</span>` : ''}</div><div class="d-grid">` +
        card('ХАРАКТЕРИСТИКИ', kv([['Издатель', esc(x.publisher)], ['Источник', esc(SRC_RU[x.source])], ['ID пакета', esc(x.id)], ['Папка', esc(x.location)]])) +
        card('ВЕРСИИ', kv([['Установлена', esc(x.version)], ['Доступна', x.available ? `<span class="avail">${esc(x.available)}</span>` : ''], ['Закрепление', x.pinned ? 'Да' : 'Нет'], ['Др. источники', x.alts && x.alts.length ? esc(x.alts.map(a => SRC_RU[a.source]).join(', ')) : undefined]])) +
        card('ОПИСАНИЕ', `<div class="advice">${note}</div>`) + '</div>';
    } else if (x.missing) {
      html = missingDetails(x);
    } else {
      const adv = ADVICE[(x.cls || '').toLowerCase()] || ADVICE_DEFAULT;
      html = `<div class="d-head"><span class="d-title">${esc(x.name)}</span>${statusPill(x, true)}</div><div class="d-grid">` +
        card('ХАРАКТЕРИСТИКИ', kv([['Производитель', esc(x.manufacturer || x.provider)], ['Класс', esc(x.cls)], ['Провайдер', esc(x.provider)], ['INF-файл', esc(x.inf)], ['ID устройства', esc(x.device_id)]])) +
        card('ВЕРСИЯ И ОБНОВЛЕНИЕ', kv([['Установлен', esc(x.version)], ['Дата', esc(x.date)], ['Доступен', x.available ? `<span class="avail">${esc(x.available)}</span>` : ''],
          ['Источник', x.available ? (x.source === 'catalog' ? 'Каталог Майкрософт' : 'Центр обновления Windows') : ''], ['Дата обновления', esc(x.avail_date)], ['Размер', x.available ? fmtBytes(x.size) : ''], ['Перезагрузка', x.available ? (x.reboot ? 'Потребуется' : 'Не нужна') : '']])) +
        card('РИСК И СОВЕТ', `<div class="risk-line"><span class="flabel">РИСК:</span> ${riskPill(x.risk)}</div><div class="advice">${esc(adv)}` +
          (x.risk === 'high' ? '<br><b style="color:var(--risk-high)">Критичный драйвер: в «Обновить рекомендуемые» не входит.</b>' : '') +
          `</div><div style="margin-top:6px"><button class="linkbtn" data-act="web">🌐 Сайт производителя</button></div>`) + '</div>';
    }
  }
  el.innerHTML = html;
}

function missingDetails(x) {
  const found = x.status === 'update';
  const ids = (x.hwids || []).slice(0, 3).map(i => `<div style="overflow-wrap:anywhere">${esc(i)}</div>`).join('');
  const vendor = x.vendor_name ? `${esc(x.vendor_name)} <span class="muted">(${x.bus === 'USB' ? 'VID' : 'VEN'}_${esc(x.ven)})</span>` : (x.ven ? `<span class="muted">${x.bus === 'USB' ? 'VID' : 'VEN'}_${esc(x.ven)} — производитель не распознан</span>` : '');
  const canIds = x.ven && x.dev && ['PCI', 'HDAUDIO', 'USB'].includes(x.bus);
  const btn = (act, text, kind) => `<button class="neo mini" data-act="${act}" ${kind ? `data-kind="${kind}"` : ''} data-free="1">${text}</button>`;
  const todo = found
    ? `<div class="advice">✔ Драйвер найден ${x.source === 'catalog' ? 'в Каталоге Майкрософт' : 'в Центре обновления Windows'}:<br><span class="muted">${esc(x.title)}</span><br>Отметьте устройство ☑ и нажмите «Обновить отмеченные».</div>`
    : `<div class="advice">Драйвер в Центре обновления и Каталоге Майкрософт не найден. Что можно сделать:</div><ol style="margin:6px 0 0;padding-left:18px;line-height:1.9">` +
      `<li>${btn('drescan', '🔄 Перечитать оборудование')} <span class="muted">— вдруг драйвер уже есть в Windows</span></li>` +
      `<li>${btn('dopen', '⚙ Необязательные обновления', 'wu')}</li>` +
      `<li>${btn('dopen', '🔎 Поиск по ID оборудования', 'search')}${canIds ? ' ' + btn('dopen', '📖 Что это за устройство', 'ids') : ''}</li>` +
      (x.vendor_name ? `<li>${btn('dopen', '🌐 Сайт производителя: ' + esc(x.vendor_name), 'vendor')}</li>` : '') + '</ol>';
  return `<div class="d-head"><span class="d-title">${esc(x.name)}</span>${statusPill(x, true)}<span class="pill ${x.risk}"><span class="dot"></span>РИСК: ${RISK_RU[x.risk].toUpperCase()}</span></div><div class="d-grid">` +
    card('ХАРАКТЕРИСТИКИ', kv([['Устройство', esc(x.name)], ['Класс', esc(x.cls) || '<span class="muted">не определён</span>'], ['Производитель', esc(x.manufacturer || x.vendor_name)],
      ['Проблема', `<span style="color:var(--risk-high)">код ${x.problem}</span>: ${esc(x.problem_text)}`], ['ID устройства', esc(x.device_id)]])) +
    card('РАСПОЗНАВАНИЕ ПО ID', kv([['Шина', esc(x.bus)], ['Производитель', vendor], [x.bus === 'USB' ? 'Устройство (PID)' : 'Устройство (DEV)', esc(x.dev)], ['Подсистема', esc(x.subsys)], ['ID оборудования', ids]])) +
    card(found ? 'ДРАЙВЕР НАЙДЕН' : 'ЧТО ДЕЛАТЬ', todo) + '</div>';
}

const FAIL_TXT = {
  not_applicable: 'winget нашёл новую версию, но её установщик не подходит к вашей установке (другой тип установщика или установка «для всех пользователей»).',
  hang: 'Установка зависла и была остановлена: не было ни вывода, ни нагрузки на процессор и диск.',
  msi_failed: 'Установщик программы (MSI) завершился ошибкой (например, код 1603). Программа сама скачала установщик и попробовала поставить его напрямую — подробности и причина в журнале.',
  error: 'Установщик завершился с ошибкой — подробности в журнале.',
};
const ADVICE = {
  display: 'Видеодрайвер. Центр обновления ставит проверенные, но часто более старые версии; самые свежие (для игр и приложений) выходят у NVIDIA / AMD / Intel. Если всё работает, обновлять необязательно.',
  net: 'Сетевой драйвер. Перед обновлением убедитесь, что есть запасной способ выйти в интернет. Если сеть работает стабильно — лучше не трогать.',
  media: 'Аудиодрайвер. Обновляйте, только если есть проблемы со звуком.',
  bluetooth: 'Bluetooth. Обновление помогает при обрывах связи; после него может понадобиться заново подключить устройства.',
  firmware: 'Прошивка (UEFI/BIOS/ME/контроллеры) — самое рискованное обновление. Подключите питание и не выключайте ПК во время установки.',
  system: 'Системный драйвер (чипсет, управление питанием). Ставьте по одному, перезагружайтесь после каждого, держите свежую точку восстановления.',
  scsiadapter: 'Контроллер накопителя. Ошибка может помешать загрузке Windows — только с точкой восстановления и копией драйвера.',
  hdc: 'Контроллер накопителя. Ошибка может помешать загрузке Windows — только с точкой восстановления и копией драйвера.',
  processor: 'Драйвер процессора/питания. Обновляйте только при рекомендации производителя.',
};
const ADVICE_DEFAULT = 'Обновляйте, если у устройства есть проблема или в обновлении исправлена нужная ошибка; иначе можно подождать.';

/* ------------------------------------------------------------ панель кнопок */
const B = (act, text, o = {}) => `<button class="neo ${o.primary ? 'primary' : ''}" data-act="${act}" ${o.free ? 'data-free="1"' : ''} ${o.title ? `title="${o.title}"` : ''}>${text}</button>`;
function renderToolbar() {
  if (tab === 'overview') { $('#toolbar').innerHTML = ''; return; }
  const u = U[tab];
  const search = `<input class="field" id="f-q" style="width:150px" placeholder="🔎  Поиск…" title="Поиск (Ctrl+F)" value="${esc(u.q)}">`;
  const sel = (id, label, val, opts) => `<select class="field" id="${id}" title="${label}">${opts.map(o => `<option value="${o[0]}" ${o[0] === val ? 'selected' : ''}>${o[1]}</option>`).join('')}</select>`;
  let l = '', r = search;
  if (tab === 'programs') {
    l = B('scan', '🔍&nbsp; ПРОВЕРИТЬ', { primary: 1 }) + B('upd', '⬆&nbsp; ОБНОВИТЬ ОТМЕЧЕННЫЕ') + B('all', '⬆⬆&nbsp; ОБНОВИТЬ ВСЕ') + '<span class="sep"></span>' + B('rb', '↩&nbsp; ОТКАТ…') + B('pin', '📌&nbsp; ЗАКРЕПИТЬ', { title: 'Закрепить версию: программа не будет обновляться' });
    r += sel('f-view', 'ПОКАЗАТЬ', u.view, [['all', 'Все записи'], ['update', 'Только с обновлениями'], ['ok', 'Актуальные'], ['pinned', 'Закреплённые'], ['unknown', 'Нет в базах']]) +
      sel('f-src', 'ИСТОЧНИК', u.src, [['all', 'Все источники'], ['winget', 'winget'], ['msstore', 'Microsoft Store'], ['choco', 'Chocolatey'], ['scoop', 'Scoop']]);
  } else if (tab === 'drivers') {
    l = B('scan', '🔍&nbsp; ПРОВЕРИТЬ', { primary: 1, title: 'Проверить драйверы (Центр обновления Windows, Каталог Майкрософт, устройства без драйвера)' }) + B('upd', '⬆&nbsp; ОБНОВИТЬ ОТМЕЧЕННЫЕ') + B('rec', '⬆⬆&nbsp; РЕКОМЕНДУЕМЫЕ', { title: 'Обновить рекомендуемые (без критичных красных)' }) + '<span class="sep"></span>' +
      B('rb', '↩&nbsp; ОТКАТ…') + B('pin', '📌&nbsp; НЕ ОБНОВЛЯТЬ') + '<span class="sep"></span>' + B('miss', '🔎&nbsp; НЕУСТАНОВЛЕННЫЕ', { title: 'Для неустановленных устройств: перечитать оборудование и найти драйверы' }) + B('web', '🌐&nbsp; САЙТ', { free: 1, title: 'Сайт производителя выбранного устройства' }) +
      B('bak', '💾&nbsp; КОПИЯ', { title: 'Сохранить копию всех драйверов' }) + B('safety', '🛡', { free: 1, title: 'Безопасность и автоматизация драйверов' });
    l += B('all', 'ПЛАН ОБНОВЛЕНИЙ');
    r += sel('f-view', 'ПОКАЗАТЬ', u.view, [['all', 'Все записи'], ['update', 'Только с обновлениями'], ['missing', 'Без драйвера'], ['pinned', 'Не обновлять'], ['high', 'Критичные (красные)']]);
  } else {
    l = B('hrb', '↩&nbsp; ОТКАТИТЬ ВЫБРАННОЕ', { primary: 1 }) + B('hlog', '📄&nbsp; ПОКАЗАТЬ ЛОГ', { free: 1 }) + B('snapshots', 'СНИМКИ') + B('verify', 'ПРОВЕРИТЬ РЕЗУЛЬТАТ') + '<span class="sep"></span>' + B('hclear', '🗑&nbsp; ОЧИСТИТЬ ИСТОРИЮ');
  }
  $('#toolbar').innerHTML = `<div class="grp">${l}</div><div class="right">${r}</div>`;
  const q = $('#f-q'); q.oninput = () => { u.q = q.value; renderTable(); };
  const v = $('#f-view'); if (v) v.onchange = () => { u.view = v.value; renderTable(); };
  const s = $('#f-src'); if (s) s.onchange = () => { u.src = s.value; renderTable(); };
  updateToolbarState();
}
function updateToolbarState() {
  const busy = !!(S && S.task);
  $$('#toolbar [data-act]').forEach(b => { b.disabled = busy && !b.dataset.free; });
  $('#btn-export').disabled = false;
}

/* --------------------------------------------------------------- вкладки */
function setTab(t) {
  if (!['overview', 'programs', 'drivers', 'history'].includes(t)) return;
  tab = t;
  document.body.dataset.view = t;
  $$('.tab').forEach(b => b.classList.toggle('active', b.dataset.tab === t));
  renderToolbar();
  if (S) renderAll();
  applySizes();
}
$('#tabs').addEventListener('click', e => { const b = e.target.closest('.tab'); if (b) setTab(b.dataset.tab); });

/* ---------------------------------------------------- таблица: взаимодействие */
const items = () => (tab === 'programs' ? S.programs : S.drivers);
function targets() {
  const u = U[tab];
  const keys = u.checked.size ? [...u.checked] : [...u.sel];
  return keys.map(k => items().find(x => x.key === k)).filter(Boolean);
}
function selectRow(key, e) {
  const u = U[tab];
  if (tab === 'history') { u.sel = Number(key); renderTable(); renderDetails(); const h = S.history.find(x => x.index === u.sel); if (h) showHistoryLog(h); return; }
  const list = rows().map(x => x.key);
  if (e && e.shiftKey && u.anchor) {
    const a = list.indexOf(u.anchor), b = list.indexOf(key);
    if (a >= 0 && b >= 0) { u.sel = new Set(list.slice(Math.min(a, b), Math.max(a, b) + 1)); }
  } else if (e && (e.ctrlKey || e.metaKey)) { u.sel.has(key) ? u.sel.delete(key) : u.sel.add(key); u.anchor = key; }
  else { u.sel = new Set([key]); u.anchor = key; }
  renderTable(); renderDetails();
}
$('#grid').addEventListener('click', e => {
  const th = e.target.closest('th');
  if (th) {
    const k = th.dataset.k, u = U[tab];
    if (k === 'chk') { toggleAllChecked(); return; }
    if (u.sort === k) u.dir = -u.dir; else { u.sort = k; u.dir = 1; }
    renderTable(); return;
  }
  const tr = e.target.closest('tbody tr'); if (!tr) return;
  const key = tr.dataset.key;
  if (e.target.closest('.cb')) {
    const u = U[tab]; u.checked.has(key) ? u.checked.delete(key) : u.checked.add(key); u.sel = new Set([key]); u.anchor = key;
    renderTable(); renderDetails(); return;
  }
  selectRow(key, e);
});
$('#grid').addEventListener('dblclick', e => {
  const tr = e.target.closest('tbody tr'); if (!tr || e.target.closest('.cb')) return;
  if (tab === 'history') return;
  const x = items().find(y => y.key === tr.dataset.key);
  if (x && x.updatable && !(S && S.task)) (tab === 'programs' ? updatePrograms([x]) : updateDrivers([x]));
});
function toggleAllChecked() {
  const u = U[tab], upd = items().filter(x => x.updatable);
  const all = upd.length && upd.every(x => u.checked.has(x.key));
  u.checked = all ? new Set() : new Set(upd.map(x => x.key));
  renderTable();
}

/* ---------------------------------------------------------- контекстное меню */
const ctx = $('#ctx');
function hideCtx() { ctx.classList.add('hidden'); }
$('#grid').addEventListener('contextmenu', e => {
  const tr = e.target.closest('tbody tr'); if (!tr) return;
  e.preventDefault();
  const u = U[tab], key = tr.dataset.key;
  if (tab === 'history') { if (u.sel !== Number(key)) selectRow(key); }
  else if (!u.sel.has(key)) { u.sel = new Set([key]); u.anchor = key; renderTable(); renderDetails(); }
  const busy = !!(S && S.task), x = tab === 'history' ? S.history.find(h => h.index === u.sel) : items().find(y => y.key === key);
  let m = [];
  if (tab === 'programs') m = [['⬆ Обновить', 'ctx-upd', !busy && x.updatable], ['↩ Откат…', 'ctx-rb', !busy], ['📌 Закрепить / открепить версию', 'ctx-pin', !busy], null,
    ['🌐 Найти установщик', 'ctx-pweb', true], ['↻ Повторить попытку (сбросить пометку)', 'ctx-pretry', !!x.failed], ['📂 Открыть папку с установщиком', 'ctx-pdl', !!x.fail_path], null,
    ['Копировать название', 'ctx-copy', true], ['Открыть папку программы', 'ctx-folder', !!x.location]];
  else if (tab === 'drivers') m = [['⬆ Обновить', 'ctx-upd', !busy && x.updatable], ['↩ Откат…', 'ctx-rb', !busy], ['📌 Не обновлять / вернуть', 'ctx-pin', !busy], null,
    ['🔎 Поиск по ID оборудования', 'ctx-dsearch', !!x.missing], ['🔄 Перечитать оборудование', 'ctx-drescan', !busy], ['🌐 Сайт производителя', 'ctx-web', true], null,
    ['Копировать название', 'ctx-copy', true]];
  else m = [['📄 Показать лог', 'ctx-log', true], ['↩ Откатить', 'ctx-hrb', !busy && x && x.ok && x.action === 'update']];
  ctx.innerHTML = m.map(i => i ? `<div class="it ${i[2] ? '' : 'dis'}" data-c="${i[1]}">${i[0]}</div>` : '<div class="sp"></div>').join('');
  ctx.classList.remove('hidden');
  const w = ctx.offsetWidth, h = ctx.offsetHeight;
  ctx.style.left = Math.min(e.clientX, innerWidth - w - 6) + 'px'; ctx.style.top = Math.min(e.clientY, innerHeight - h - 6) + 'px';
});
ctx.addEventListener('click', e => {
  const it = e.target.closest('.it'); if (!it || it.classList.contains('dis')) return;
  hideCtx();
  const c = it.dataset.c, one = () => (tab === 'history' ? S.history.find(h => h.index === U.history.sel) : targets()[0]);
  ({
    'ctx-upd': () => (tab === 'programs' ? updatePrograms(U.programs.sel.size ? [...U.programs.sel].map(k => S.programs.find(p => p.key === k)) : []) : updateDrivers([...U.drivers.sel].map(k => S.drivers.find(p => p.key === k)))),
    'ctx-rb': () => (tab === 'programs' ? rollbackProgram() : rollbackDriver()), 'ctx-pin': () => pinSelected(),
    'ctx-copy': () => { const x = one(); if (x) navigator.clipboard.writeText(x.name); toast('Название скопировано'); },
    'ctx-folder': () => { const x = one(); if (x) act('/api/programs/open_folder', { key: x.key }); },
    'ctx-dsearch': () => ACTIONS.dopen({ dataset: { kind: 'search' } }), 'ctx-drescan': () => ACTIONS.drescan(),
    'ctx-pweb': () => ACTIONS.pweb(), 'ctx-pretry': () => ACTIONS.pretry(), 'ctx-pdl': () => ACTIONS.pdl(),
    'ctx-web': () => vendor(), 'ctx-log': () => { const h = one(); if (h) showHistoryLog(h); }, 'ctx-hrb': () => historyRollback(),
  })[c]();
});
document.addEventListener('mousedown', e => { if (!e.target.closest('#ctx')) hideCtx(); });
addEventListener('resize', hideCtx); addEventListener('blur', hideCtx);
$('#table-pane').addEventListener('scroll', hideCtx);

/* ------------------------------------------------------------------ диалоги */
function modal({ title, body, buttons, wide, onMount }) {
  return new Promise(res => {
    const ovl = document.createElement('div'); ovl.className = 'ovl';
    ovl.innerHTML = `<div class="modal ${wide ? 'wide' : ''}" role="dialog"><h3>${esc(title)}</h3><div class="mbody"></div><div class="mfoot"></div></div>`;
    const mb = $('.mbody', ovl); typeof body === 'string' ? (mb.innerHTML = body) : mb.appendChild(body);
    const foot = $('.mfoot', ovl);
    const onKey = e => { if (e.key === 'Escape') { e.stopPropagation(); close(null); } };
    const close = v => { ovl.remove(); document.removeEventListener('keydown', onKey, true); res(v); };
    buttons.forEach(b => { const x = document.createElement('button'); x.className = 'neo' + (b.primary ? ' primary' : '') + (b.danger ? ' danger' : ''); x.innerHTML = b.text; x.onclick = () => close(b.collect ? b.collect(ovl) : (b.value === undefined ? true : b.value)); foot.appendChild(x); });
    document.addEventListener('keydown', onKey, true);
    ovl.addEventListener('mousedown', e => { if (e.target === ovl) close(null); });
    $('#modal-root').appendChild(ovl); onMount && onMount(ovl);
    (foot.querySelector('.primary') || foot.lastChild).focus();
  });
}
const listHtml = (arr, f) => '<ul>' + arr.slice(0, 14).map(f).join('') + (arr.length > 14 ? `<li class="muted">…и ещё ${arr.length - 14}</li>` : '') + '</ul>';

async function showUpdatePlan() {
  let items;
  try { items = (await api('/api/plan')).items; } catch (e) { return toast(e.message, true); }
  if (!items.length) return toast('Доступных обновлений нет');
  const mode = S.settings.close_mode;
  const rows = items.map((p, i) => {
    const running = p.processes || [];
    const close = p.kind === 'program' && running.length && mode !== 'never';
    const source = SRC_RU[p.source] || p.source;
    return `<div class="plan-row"><div><b>${esc(p.name)}</b> <span class="muted">· ${p.kind === 'driver' ? 'Драйвер' : 'Программа'}</span><br>
      <span class="muted">${esc(p.from) || '?'} → </span><span class="avail">${esc(p.to) || '?'}</span> · ${esc(source)}
      <br><span class="muted">Риск ${p.kind === 'driver' ? esc(RISK_RU[p.risk] || 'неизвестен') : 'не оценён'}</span>
      ${p.reboot ? '<br><span class="plan-warn">Нужна перезагрузка</span>' : ''}
      ${p.warning ? '<br><span class="plan-warn">' + esc(p.warning) + '</span>' : ''}
      ${running.length ? '<br><span class="plan-warn">Запущено · ' + esc(running.join(', ')) + '</span>' : ''}</div>
      <select class="field plan-action" data-i="${i}" aria-label="Действие">
        <option value="skip" ${!p.default ? 'selected' : ''}>Пропустить</option>
        <option value="update" ${p.default && (!close || mode === 'ask') ? 'selected' : ''}>Обновить</option>
        ${close ? '<option value="close" ' + (p.default && mode === 'auto' ? 'selected' : '') + '>Закрыть и обновить</option>' : ''}
      </select></div>`;
  }).join('');
  const r = await modal({ title: 'План обновлений', wide: 1,
    body: `<p>Проверьте версии и выберите действие для каждого обновления.</p><div class="note">Закрытие программ может привести к потере несохранённых данных. Критичные драйверы и прошлые неудачные попытки можно включить вручную.</div>${rows}`,
    buttons: [{ text: 'ОТМЕНА', value: null }, { text: 'ВЫПОЛНИТЬ ПЛАН', primary: 1, collect: o => {
      const choices = $$('.plan-action', o).filter(e => e.value !== 'skip').map(e => {
        const p = items[Number(e.dataset.i)]; return { kind: p.kind, key: p.key, close: e.value === 'close' };
      });
      return choices.length ? choices : null;
    } }] });
  if (r) await act('/api/plan', { choices: r });
}

async function showSnapshots() {
  let list;
  try { list = (await api('/api/snapshots')).snapshots; } catch (e) { return toast(e.message, true); }
  const options = selected => list.map(s => `<option value="${esc(s.id)}" ${s.id === selected ? 'selected' : ''}>${esc(s.time)} · ${esc(s.label)} (${s.count})</option>`).join('');
  const body = list.length < 2 ? '<p>Для сравнения нужны два снимка. Создайте снимок текущего состояния.</p>' :
    `<label>До <select class="field" id="snap-from">${options(list[1].id)}</select></label>
      <label>После <select class="field" id="snap-to">${options(list[0].id)}</select></label><div id="snap-diff"></div>`;
  const r = await modal({ title: 'Снимки состояния', wide: 1, body,
    buttons: [{ text: 'ЗАКРЫТЬ', value: null }, { text: 'СОЗДАТЬ СНИМОК', primary: 1, value: 'capture' }],
    onMount: o => {
      if (list.length < 2) return;
      const load = async () => {
        const out = $('#snap-diff', o);
        try {
          const d = await api('/api/snapshots?from=' + encodeURIComponent($('#snap-from', o).value) + '&to=' + encodeURIComponent($('#snap-to', o).value));
          out.innerHTML = d.changes.length ? '<ul>' + d.changes.map(c => `<li>${esc(c.name)} · ${esc({ added: 'Добавлено', removed: 'Удалено', changed: 'Изменено' }[c.change])} · ${esc(c.from) || '—'} → ${esc(c.to) || '—'}</li>`).join('') + '</ul>' : '<p>Изменений нет.</p>';
        } catch (e) { out.textContent = e.message; }
      };
      $('#snap-from', o).onchange = load; $('#snap-to', o).onchange = load; load();
    } });
  if (r === 'capture') { const result = await act('/api/snapshots'); if (result) toast('Создание снимка запущено'); }
}

/* ------------------------------------------------------------ действия: программы */
async function updatePrograms(list) {
  list = (list || []).filter(p => p && p.updatable);
  if (!list.length) return toast('Нет программ с обновлениями среди выбранных. Отметьте ☑ нужные.');
  let found = [];
  const mode = S.settings.close_mode;
  if (mode !== 'never') { try { found = (await api('/api/programs/precheck', { keys: list.map(p => p.key) })).found || []; } catch { } }
  let body = `<p>Будут обновлены программы (${list.length}):</p>` + listHtml(list, p => `<li>${esc(p.name)}: <span class="muted">${esc(p.version)}</span> → <span class="avail">${esc(p.available)}</span></li>`);
  if (found.length) {
    body += `<div class="dcard" style="border-color:rgba(255,122,61,.5)"><h4 style="color:var(--risk-mid)">ЗАПУЩЕНЫ ПРОГРАММЫ</h4>` +
      listHtml(found, f => `<li>${esc(f.name)} <span class="muted">(${esc(f.procs.join(', '))})</span></li>`) +
      (mode === 'ask' ? '<label class="opt"><input type="checkbox" id="m-close" checked> Закрыть их перед обновлением <small>(несохранённые данные могут быть потеряны)</small></label>'
        : '<div class="note">Режим «закрывать автоматически»: они будут закрыты перед обновлением.</div>') + '</div>';
  }
  const r = await modal({ title: 'Обновить программы?', body, buttons: [{ text: 'ОТМЕНА', value: null }, { text: '⬆&nbsp; ОБНОВИТЬ', primary: 1, collect: o => ({ close: found.length ? (mode === 'auto' || !!$('#m-close', o)?.checked) : false }) }] });
  if (!r) return;
  await act('/api/programs/update', { keys: list.map(p => p.key), close: r.close });
}

async function rollbackProgram(prefill, forced) {
  const p = forced || targets()[0];
  if (!p) return toast('Выберите программу в таблице');
  if (!p.id || !p.source || p.source === 'msstore') return modal({ title: 'Откат недоступен', body: '<p>Откат работает для программ из winget, Chocolatey и Scoop.<br>Для Microsoft Store и программ, не найденных в базах, он невозможен.</p>', buttons: [{ text: 'ПОНЯТНО', primary: 1 }] });
  const hist = S.history.find(h => h.kind === 'program' && h.name === p.name && h.action === 'update' && h.ok);
  const pre = prefill || (hist ? hist.from : '');
  const r = await modal({
    title: 'Откат на предыдущую версию',
    body: `<p><b>${esc(p.name)}</b><br><span class="muted">Сейчас: ${esc(p.version) || '?'} · источник: ${esc(SRC_RU[p.source])}</span></p>
      <p>Версия, на которую нужно откатиться:</p><input class="field" id="rb-ver" list="rb-list" style="width:100%" value="${esc(pre)}"><datalist id="rb-list"></datalist>
      <div class="note" id="rb-hint">Загружаю список доступных версий…</div>
      <div class="note">Программа будет переустановлена указанной версией. Закройте её перед откатом. После отката рекомендуется закрепить версию (📌).</div>`,
    buttons: [{ text: 'ОТМЕНА', value: null }, { text: '↩&nbsp; ОТКАТИТЬ', primary: 1, collect: o => $('#rb-ver', o).value.trim() || null }],
    onMount: async o => {
      try {
        const v = (await api('/api/programs/versions?key=' + encodeURIComponent(p.key))).versions || [];
        $('#rb-list', o).innerHTML = v.map(x => `<option value="${esc(x)}">`).join('');
        $('#rb-hint', o).textContent = v.length ? `Найдено версий: ${v.length} — выберите из списка или введите вручную` : 'Список версий недоступен — введите номер вручную';
        if (!$('#rb-ver', o).value && v.length) $('#rb-ver', o).value = v[1] || v[0];
      } catch { const h = $('#rb-hint', o); if (h) h.textContent = 'Список версий недоступен — введите номер вручную'; }
    },
  });
  if (!r) return;
  await act('/api/programs/rollback', { key: p.key, version: r, close: false });
}

async function pinSelected() {
  const u = U[tab], keys = u.sel.size ? [...u.sel] : [...u.checked];
  if (!keys.length) return toast('Выберите ' + (tab === 'programs' ? 'программу' : 'драйвер') + ' в таблице');
  await act('/api/' + tab + '/pin', { keys });
}

/* -------------------------------------------------------------- действия: драйверы */
async function updateDrivers(list) {
  list = (list || []).filter(d => d && d.updatable);
  if (!list.length) return toast('Нет драйверов с обновлениями среди выбранных. Отметьте ☑ нужные.');
  const o = S.settings.drivers, high = list.some(d => d.risk === 'high');
  const steps = [o.restore_point && 'создаётся точка восстановления (если включена «Защита системы»)', o.backup && 'сохраняется копия текущего драйвера для отката', 'драйверы ставятся по одному, затем возможна перезагрузка'].filter(Boolean);
  const body = `<p>Будут установлены драйверы из Центра обновления Windows (${list.length}):</p>` +
    listHtml(list, d => `<li>${riskPill(d.risk)} ${esc(d.name)}: <span class="muted">${esc(d.version) || '?'}</span> → <span class="avail">${esc(d.available)}</span></li>`) +
    '<p class="note">' + steps.map(s => '• ' + esc(s)).join('<br>') + '</p>' +
    (high ? '<div class="dcard" style="border-color:rgba(255,61,90,.6)"><h4 style="color:var(--risk-high)">КРИТИЧНЫЕ ДРАЙВЕРЫ</h4>Среди выбранных есть чипсет, система, накопители или прошивки. Продолжайте, только если уверены.</div>' : '');
  const r = await modal({ title: 'Обновить драйверы?', body, wide: 1, buttons: [{ text: 'ОТМЕНА', value: null }, { text: '⬆&nbsp; УСТАНОВИТЬ', primary: 1, danger: high, value: true }] });
  if (r) await act('/api/drivers/update', { keys: list.map(d => d.key) });
}
async function rollbackDriver() {
  const d = targets()[0]; if (!d) return toast('Выберите драйвер в таблице');
  const h = S.history.find(x => x.kind === 'driver' && x.name === d.name && x.action === 'update' && x.ok);
  if (!h) return modal({ title: 'Откат недоступен', body: '<p>Нет записи об обновлении этого драйвера через программу.<br><br>Откат доступен для драйверов, обновлённых здесь (см. «История и откат»). Для остальных: Диспетчер устройств → Свойства → Драйвер → Откатить.</p>', buttons: [{ text: 'ПОНЯТНО', primary: 1 }] });
  driverRollbackEntry(h);
}
async function driverRollbackEntry(h) {
  const r = await modal({ title: 'Откат драйвера', body: `<p>Откатить <b>${esc(h.name)}</b> с версии ${esc(h.to)} на ${esc(h.from) || 'предыдущую'}?</p><p class="note">Текущий пакет драйвера будет удалён, ${h.backup ? 'восстановлена сохранённая копия' : 'Windows выберет предыдущий или встроенный драйвер (копии нет)'}. Может потребоваться перезагрузка.</p>`, buttons: [{ text: 'ОТМЕНА', value: null }, { text: '↩&nbsp; ОТКАТИТЬ', primary: 1, value: true }] });
  if (r) await act('/api/drivers/rollback', { index: h.index });
}
function vendor() { const d = targets()[0]; if (!d) return toast('Выберите драйвер в таблице'); act('/api/drivers/vendor', { key: d.key }).then(r => r && toast('Открываю: ' + r.label)); }

/* ----------------------------------------------------------------- история */
async function historyRollback() {
  const h = S.history.find(x => x.index === U.history.sel);
  if (!h) return toast('Выберите запись в списке');
  if (!h.ok || h.action !== 'update') return toast('Откатить можно только успешное обновление');
  if (h.kind === 'driver') return driverRollbackEntry(h);
  const p = S.programs.find(x => x.name === h.name);
  if (!p) return toast('Программа «' + h.name + '» не найдена в текущем списке — выполните проверку');
  rollbackProgram(h.from, p);
}

/* ------------------------------------------------------------------ журнал */
const logEl = $('#log'), jobs = new Map();
const lineClass = t => /[⚠❌✖⏱]|ERROR|Ошибка/.test(t) ? 'err' : /✔|Successfully|успешно установлен/.test(t) ? 'ok' : /^\s*(⬆|↩|▶|💾|🛟|⏹|🌐)/.test(t) ? 'head' : /^\s{3}/.test(t) ? 'sub' : '';
const nearBottom = () => logEl.scrollHeight - logEl.scrollTop - logEl.clientHeight < 40;
function mkLine(t) { const d = document.createElement('div'); d.className = 'ln ' + lineClass(t); d.textContent = t; return d; }
function addLog(jid, text) {
  const stick = nearBottom(); let host = logEl;
  if (jid) { host = jobs.get(jid); if (!host) { host = document.createElement('div'); host.className = 'job'; host.dataset.jid = jid; logEl.appendChild(host); jobs.set(jid, host); } }
  host.appendChild(mkLine(text));
  while (logEl.childElementCount > 600) { const f = logEl.firstChild; if (f.dataset && f.dataset.jid) jobs.delete(f.dataset.jid); f.remove(); }
  if (stick) logEl.scrollTop = logEl.scrollHeight;
}
function focusJob(host) {
  $$('.job.focus').forEach(e => e.classList.remove('focus')); $$('.ln.target').forEach(e => e.classList.remove('target'));
  host.classList.add('focus'); ensureLogVisible();
  const err = host.querySelector('.ln.err');
  if (err) { err.classList.add('target'); err.scrollIntoView({ block: 'center' }); } else host.scrollIntoView({ block: 'start' });
  return !!err;
}
async function showHistoryLog(h) {
  const jid = h.jid || 'h' + h.index; let host = jobs.get(jid);
  if (!host) {
    let r; try { r = await api('/api/history/log?i=' + h.index); } catch (e) { return toast(e.message, true); }
    if (!r.lines || !r.lines.length) return toast('Для этой записи журнал не сохранился');
    const sep = mkLine(`──── Журнал: ${h.name} · ${h.time} ────`); sep.className = 'ln sepline'; logEl.appendChild(sep);
    host = document.createElement('div'); host.className = 'job'; host.dataset.jid = jid; r.lines.forEach(l => host.appendChild(mkLine(l)));
    logEl.appendChild(host); jobs.set(jid, host);
  }
  const had = focusJob(host);
  $('#bstatus').textContent = `Журнал: ${h.name} — ` + (had ? 'показана ошибка.' : 'ошибок в записи нет.');
}
$('#log-clear').onclick = () => { logEl.innerHTML = ''; jobs.clear(); };
$('#log-copy').onclick = () => { navigator.clipboard.writeText(logEl.innerText); toast('Журнал скопирован'); };

/* -------------------------------------------------------- разделители / размеры */
/* Размеры панелей и окна хранятся в settings.json (а не в браузере: адрес окна каждый раз другой). */
let SAVED = {}; try { SAVED = JSON.parse(document.querySelector('meta[name=ui]').content) || {}; } catch { }
let logH = SAVED.log_h || 120, detH = SAVED.details_h || 215;
let uiTimer = null, uiPending = {};
function saveUI(patch) {
  Object.assign(uiPending, patch); clearTimeout(uiTimer);
  uiTimer = setTimeout(() => { const p = uiPending; uiPending = {}; api('/api/ui', p).catch(() => { }); }, 400);
}
function flushUI() { // при закрытии окна — отправить немедленно
  const m = winMetrics(); if (m) Object.assign(uiPending, m);
  if (Object.keys(uiPending).length) { navigator.sendBeacon('/api/ui?t=' + TOKEN, new Blob([JSON.stringify(uiPending)], { type: 'application/json' })); uiPending = {}; }
}
let lastWin = '';
function winMetrics() {
  const max = outerWidth >= screen.availWidth - 2 && outerHeight >= screen.availHeight - 2;
  const m = max ? { win_max: true } : { win_w: outerWidth, win_h: outerHeight, win_x: screenX, win_y: screenY, win_max: false };
  if (!max && (outerWidth < 600 || outerHeight < 400)) return null;
  const key = JSON.stringify(m); if (key === lastWin) return null; lastWin = key; return m;
}
setInterval(() => { const m = winMetrics(); if (m) saveUI(m); }, 1500);
addEventListener('pagehide', flushUI);
const MIN_TABLE = 110, MIN_DET = 90, MIN_LOG = 60, SPL = 9;
function applySizes() {
  const work = $('#work').getBoundingClientRect().height; if (!work) return;
  const maxLog = Math.max(MIN_LOG, work - 8 - (MIN_TABLE + SPL + MIN_DET) - 2);
  logH = Math.min(Math.max(logH, MIN_LOG), maxLog);
  const contentH = work - 8 - logH - 2;
  const maxDet = Math.max(MIN_DET, contentH - MIN_TABLE - SPL - 2);
  detH = Math.min(Math.max(detH, MIN_DET), maxDet);
  document.documentElement.style.setProperty('--log-h', logH + 'px');
  document.documentElement.style.setProperty('--details-h', detH + 'px');
}
function ensureLogVisible() { if (logH < 130) { logH = 200; applySizes(); saveUI({ log_h: Math.round(logH) }); } }
function splitter(el, onMove) {
  el.addEventListener('pointerdown', e => {
    e.preventDefault(); el.setPointerCapture(e.pointerId); el.classList.add('drag'); document.body.classList.add('resizing');
    const move = ev => { onMove(ev); applySizes(); };
    const up = () => { el.classList.remove('drag'); document.body.classList.remove('resizing'); el.removeEventListener('pointermove', move); el.removeEventListener('pointerup', up); saveUI({ log_h: Math.round(logH), details_h: Math.round(detH) }); };
    el.addEventListener('pointermove', move); el.addEventListener('pointerup', up);
  });
}
/* Граница журнала меняет ТОЛЬКО высоту журнала: таблица остаётся на месте (её верх не двигается), нижняя часть окна подстраивается. */
splitter($('#split-log'), ev => { const r = $('#work').getBoundingClientRect(); logH = r.bottom - ev.clientY - 4; });
/* Граница описания меняет высоту описания; описание и таблица не перекрываются (минимальные высоты). */
splitter($('#split-details'), ev => { const r = $('#content').getBoundingClientRect(); detH = r.bottom - ev.clientY - 1; });
addEventListener('resize', applySizes);

/* ------------------------------------------------------------ настройки / справка */
function openSettings(scrollTo) {
  const s = S.settings, t = S.tools || {}, d = s.drivers;
  const cb = (id, label, on, dis, note) => `<label class="opt ${dis ? 'dis' : ''}"><input type="checkbox" id="${id}" ${on ? 'checked' : ''} ${dis ? 'disabled' : ''}> ${label}${note ? ` <small>${note}</small>` : ''}</label>`;
  const rd = (v, l) => `<label class="opt"><input type="radio" name="cm" value="${v}" ${s.close_mode === v ? 'checked' : ''}> ${l}</label>`;
  const body = `<div class="set-sec"><h5>ИСТОЧНИКИ ОБНОВЛЕНИЙ ПРОГРАММ</h5>
      ${cb('s-winget', 'winget', s.sources.winget, !t.winget, t.winget ? '' : '(не найден)')}${cb('s-msstore', 'Microsoft Store (через winget)', s.sources.msstore, !t.winget)}
      ${cb('s-choco', 'Chocolatey', s.sources.choco, !t.choco, t.choco ? '' : '(не найден)')}${cb('s-scoop', 'Scoop', s.sources.scoop, !t.scoop, t.scoop ? '' : '(не найден)')}
      <div class="note">Chocolatey и Scoop необязательны: если установлены — используются автоматически.</div></div>
    <div class="set-sec"><h5>ЗАКРЫТИЕ ЗАПУЩЕННЫХ ПРОГРАММ ПЕРЕД ОБНОВЛЕНИЕМ</h5>${rd('ask', 'Спрашивать каждый раз')}${rd('auto', 'Закрывать автоматически')}${rd('never', 'Не закрывать')}</div>
    <div class="set-sec"><h5>ЗАВИСАНИЕ УСТАНОВКИ</h5>
      <label class="opt">Программы: остановить, если нет активности (вывод, процессор, диск) <input class="field num" type="number" id="s-idle" min="10" max="3600" value="${s.idle_seconds}"> сек</label>
      <label class="opt">Драйверы: остановить, если нет прогресса <input class="field num" type="number" id="s-didle" min="30" max="7200" value="${s.driver_idle_seconds}"> сек</label>
      <div class="note">Драйверы ставит служба Windows, поэтому для них лимит больше.</div></div>
    <div class="set-sec" id="sec-drv"><h5>ДРАЙВЕРЫ: БЕЗОПАСНОСТЬ И АВТОМАТИЗАЦИЯ</h5>
      ${cb('d-rp', 'Создавать точку восстановления перед установкой', d.restore_point)}${cb('d-bk', 'Сохранять копию текущего драйвера (для отката)', d.backup)}
      ${cb('d-hr', '«Обновить рекомендуемые» не трогает критичные (красные)', d.skip_high_risk)}${cb('d-hi', 'Скрывать встроенные драйверы Windows', d.hide_inbox, 0, '(применится при следующей проверке)')}
      ${cb('d-ss', 'Проверять драйверы при запуске', d.scan_on_start)}${cb('d-cat', 'Искать драйверы также в Каталоге Майкрософт', d.catalog, 0, '(применится при следующей проверке)')}</div>
    <div class="note">Данные программы: ${esc(S.data_dir)}</div>`;
  const save = async o => {
    const v = id => $(id, o);
    await act('/api/settings', {
      sources: { winget: v('#s-winget').checked, msstore: v('#s-msstore').checked, choco: v('#s-choco').checked, scoop: v('#s-scoop').checked },
      close_mode: (o.querySelector('input[name=cm]:checked') || {}).value || 'ask',
      idle_seconds: Number(v('#s-idle').value), driver_idle_seconds: Number(v('#s-didle').value),
      drivers: { restore_point: v('#d-rp').checked, backup: v('#d-bk').checked, skip_high_risk: v('#d-hr').checked, hide_inbox: v('#d-hi').checked, scan_on_start: v('#d-ss').checked, catalog: v('#d-cat').checked },
    });
  };
  modal({
    title: 'Настройки', body, wide: 1, buttons: [{ text: 'ГОТОВО', primary: 1, collect: () => true }],
    onMount: o => {
      o.addEventListener('change', () => save(o));
      if (scrollTo) $('#sec-drv', o).scrollIntoView();
    },
  });
}
const HELP = `КАК ПОЛЬЗОВАТЬСЯ

• Проверка запускается сама при старте (и по кнопке «Проверить» / F5): сначала программы, затем драйверы.
• Программы и драйверы с обновлениями всегда стоят в начале списка. Отметьте их галочкой ☑ (клик по ☑ в заголовке отмечает все) и нажмите «Обновить отмеченные».
• Если программа запущена, вас спросят, можно ли её закрыть: сначала отправляется обычная команда закрытия окна, затем принудительная.
• Если установка зависла (нет вывода, нагрузки на процессор и диск), через 90 секунд (настраивается) процесс будет остановлен автоматически; кнопка «■ СТОП» останавливает установку вручную.

📌 ЗАКРЕПИТЬ ВЕРСИЮ / НЕ ОБНОВЛЯТЬ — элемент пропускается при «Обновить все».
↩ ОТКАТ — установит выбранную старую версию (winget, Chocolatey, Scoop). У драйверов откат использует сохранённую копию.

ДРАЙВЕРА — проверка идёт через Центр обновления Windows и (по умолчанию) Каталог Майкрософт; в обоих только драйверы, подписанные Майкрософт (WHQL). Свежие драйверы OEM вне этих источников (как в Driver Booster) не находятся — для них в описании есть ссылки на сайты производителей. Перед установкой создаётся точка восстановления и копия текущего драйвера. Риск: низкий / средний / высокий (чипсет, система, накопители, прошивки). «Обновить рекомендуемые» высокий риск не трогает. Видеодрайверы обычно свежее на сайте производителя.

УСТРОЙСТВА БЕЗ ДРАЙВЕРА — вкладка «Драйвера» показывает их первыми (красная плашка «НЕТ ДРАЙВЕРА»). Если драйвер есть в Центре обновления или Каталоге Майкрософт, он помечен «ДРАЙВЕР НАЙДЕН» и ставится как обычное обновление. Иначе в описании — распознавание производителя по ID, «Перечитать оборудование» (pnputil /scan-devices), поиск по ID, определение устройства и сайт производителя. Кнопка «🔎 Для неустановленных» перечитывает оборудование и включает фильтр «Без драйвера».\n\nИСТОРИЯ И ОТКАТ — клик по записи показывает её лог в журнале и подсвечивает ошибку.
ЖУРНАЛ — потяните границу над ним, чтобы изменить высоту. Граница между таблицей и описанием тоже перетаскивается.

Горячие клавиши: F5 — проверить · Ctrl+F — поиск · Ctrl+A — отметить все обновления · Пробел — отметить строку · ПКМ — меню.`;
$('#btn-settings').onclick = () => openSettings();
$('#btn-help').onclick = () => modal({ title: 'Справка', body: `<pre>${esc(HELP)}</pre><div class="note">Update Checker v${esc(VERSION)}</div>`, wide: 1, buttons: [{ text: 'ЗАКРЫТЬ', primary: 1 }] });

/* ------------------------------------------------------ панель: общие кнопки */
const ACTIONS = {
  scan: () => act('/api/scan/' + tab),
  upd: () => (tab === 'programs' ? updatePrograms(targets()) : updateDrivers(targets())),
  all: showUpdatePlan,
  snapshots: showSnapshots,
  verify: () => {
    const h = S.history.find(x => x.index === U.history.sel);
    if (!h || !h.ok) return toast('Выберите успешную установку в истории');
    act('/api/history/verify', { index: h.index });
  },
  miss: async () => { U.drivers.view = 'missing'; renderToolbar(); renderTable(); await act('/api/drivers/rescan_hw'); },
  drescan: () => act('/api/drivers/rescan_hw'),
  dopen: async b => {
    const d = S.drivers.find(x => x.key === U.drivers.anchor) || targets()[0]; if (!d) return toast('Выберите устройство в таблице');
    const r = await act('/api/drivers/open', { key: d.key, kind: b.dataset.kind }); if (r) toast('Открываю: ' + r.label);
  },
  pweb: async () => { const p = targets()[0] || S.programs.find(x => x.key === U.programs.anchor); if (!p) return toast('Выберите программу в таблице'); const r = await act('/api/programs/web', { key: p.key }); if (r) toast('Открываю поиск установщика'); },
  pdl: async () => { const p = targets()[0] || S.programs.find(x => x.key === U.programs.anchor); if (!p) return toast('Выберите программу в таблице'); const r = await act('/api/programs/open_download', { key: p.key }); if (r) toast('Открываю папку с установщиком'); },
  pretry: () => { const keys = [...U.programs.sel]; if (keys.length) act('/api/programs/clear_failed', { keys }).then(() => toast('Пометка снята — программа снова попадёт в «Обновить все»')); },
  rec: () => { const skip = S.settings.drivers.skip_high_risk, l = S.drivers.filter(d => d.updatable && !(skip && d.risk === 'high')); l.length ? updateDrivers(l) : toast('Нет рекомендуемых обновлений. Критичные (красные) отмечайте вручную.'); },
  rb: () => (tab === 'programs' ? rollbackProgram() : rollbackDriver()), pin: pinSelected, web: vendor, bak: () => act('/api/drivers/backup_all'),
  safety: () => openSettings(true), hrb: historyRollback,
  hlog: () => { const h = S.history.find(x => x.index === U.history.sel); h ? showHistoryLog(h) : toast('Выберите запись в списке'); },
  hclear: async () => { if (S.history.length && await modal({ title: 'Очистить историю?', body: '<p>Все записи истории будут удалены.</p>', buttons: [{ text: 'ОТМЕНА', value: null }, { text: 'ОЧИСТИТЬ', danger: 1, value: true }] })) act('/api/history/clear'); },
};
document.addEventListener('click', e => {
  const go = e.target.closest('[data-go]');
  if (go) { setTab(go.dataset.go); return; }
  const scan = e.target.closest('[data-scan]');
  if (scan && !scan.disabled) { const kind = scan.dataset.scan; setTab(kind); act('/api/scan/' + kind); return; }
  const b = e.target.closest('[data-act]'); if (b && !b.disabled) { const f = ACTIONS[b.dataset.act]; f && f(b); }
  if (e.target.id === 'btn-admin') act('/api/restart_admin').then(r => r && toast('Перезапуск от имени администратора…'));
});
$('#btn-stop').onclick = () => act('/api/stop');
$('#btn-export').onclick = () => { const a = document.createElement('a'); a.href = `/api/export.csv?tab=${tab === 'drivers' ? 'drivers' : 'programs'}&t=${TOKEN}`; a.click(); toast('Список сохраняется в папку «Загрузки»'); };

addEventListener('keydown', e => {
  if (e.key === 'F5') { e.preventDefault(); if (S && !S.task && tab !== 'history') { if (tab === 'overview') setTab('programs'); ACTIONS.scan(); } return; }
  const typing = /INPUT|SELECT|TEXTAREA/.test((e.target.tagName || ''));
  if (e.ctrlKey && e.key.toLowerCase() === 'f') { e.preventDefault(); if (tab === 'overview') setTab('programs'); $('#f-q')?.focus(); return; }
  if (typing || tab === 'overview' || tab === 'history' || $('#modal-root').childElementCount) return;
  if (e.ctrlKey && e.key.toLowerCase() === 'a') { e.preventDefault(); toggleAllChecked(); }
  if (e.key === ' ') { e.preventDefault(); const u = U[tab]; items().filter(x => u.sel.has(x.key) && x.updatable).forEach(x => (u.checked.has(x.key) ? u.checked.delete(x.key) : u.checked.add(x.key))); renderTable(); }
});

/* ------------------------------------------------------- связь с сервером */
async function refresh() {
  try { S = await api('/api/state'); } catch (e) { return; }
  const t = prevTask ? prevTask.kind : '', now = S.task ? S.task.kind : '';
  if (t && !now) {                       // операция завершилась: после проверки список снова начинается с обновлений
    if (t === 'scan_programs') { U.programs.sort = null; U.programs.checked = new Set([...U.programs.checked].filter(k => S.programs.some(p => p.key === k && p.updatable))); $('#table-pane').scrollTop = 0; }
    if (t === 'scan_drivers') { U.drivers.sort = null; U.drivers.checked = new Set([...U.drivers.checked].filter(k => S.drivers.some(p => p.key === k && p.updatable))); $('#table-pane').scrollTop = 0; }
  }
  prevTask = S.task;
  // программа, у которой только что не удалось обновление, перестаёт быть отмеченной (чтобы не повторять попытку молча)
  const nowFailed = new Set(S.programs.filter(p => p.failed).map(p => p.key));
  nowFailed.forEach(k => { if (!prevFailed.has(k)) U.programs.checked.delete(k); });
  prevFailed = nowFailed;
  renderAll();
}
function connect() {
  const es = new EventSource('/api/events?t=' + TOKEN);
  es.onmessage = m => {
    const e = JSON.parse(m.data);
    if (e.t === 'log') addLog(e.jid, e.text);
    else if (e.t === 'state') { clearTimeout(scanTimer); scanTimer = setTimeout(refresh, 80); }
    else if (e.t === 'progress') { if (S) { S.progress = { done: e.done || 0, total: e.total || 0, text: e.text || '' }; renderBottom(); } }
    else if (e.t === 'toast') toast(e.text, e.kind === 'err');
    else if (e.t === 'reboot') askReboot();
  };
}
async function askReboot() {
  const r = await modal({ title: 'Перезагрузка', body: '<p>Для завершения установки драйверов нужна перезагрузка.</p><p class="note">Компьютер перезагрузится через 15 секунд. Сохраните открытые документы.</p>', buttons: [{ text: 'ПОЗЖЕ', value: null }, { text: 'ПЕРЕЗАГРУЗИТЬ', primary: 1, danger: 1, value: true }] });
  if (r) act('/api/reboot');
}
setInterval(() => api('/api/ping', {}).catch(() => { }), 3000);
renderToolbar(); applySizes(); connect(); refresh();
setTimeout(applySizes, 150);
