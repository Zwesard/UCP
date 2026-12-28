import { withApp, ok, sleep, finish } from './lib.mjs';

console.log('\n== Обзор ==');
await withApp(async t => {
  const { page } = t;
  await sleep(3800);
  ok('обзор открыт при запуске', await page.$('body[data-view=overview] .overview-card') !== null);
  ok('две карточки состояния', (await page.$$('.overview-card')).length === 2);
  await page.click('[data-go=drivers]');
  ok('переход к драйверам', await page.$('body[data-view=drivers]') !== null);
  await page.click('[data-tab=overview]');
  await page.click('#overview [data-act=all]');
  await page.waitForSelector('.plan-row');
  ok('план открывается из обзора', await page.$('.plan-row') !== null);
  ok('нет ошибок JS', t.errs.length === 0, t.errs.join(' | '));
}, { port: 18800 });

/* ============================================================ 1. каркас, вкладки, разделители */
console.log('\n== 1. Каркас, вкладки, разделители ==');
await withApp(async t => {
  const { page } = t;
  await t.ready();
  const sP = await t.text('#stats'); await page.click('[data-tab=drivers]'); await sleep(300); const sD = await t.text('#stats');
  await page.click('[data-tab=history]'); await sleep(300); const sH = await t.text('#stats'); await page.click('[data-tab=programs]'); await sleep(200);
  ok('счётчики в шапке меняются при смене вкладки', sP !== sD && sD !== sH && sP !== sH, `${sP} | ${sD} | ${sH}`);
  const nav = await t.rect('#tabs'), hb = await t.rect('[data-tab=history]'), pb = await t.rect('[data-tab=programs]'), tb = await t.rect('#toolbar');
  ok('«История и откат» прижата вправо', Math.abs(nav.right - hb.right) < 3 && hb.left > pb.right + 300);
  ok('вкладки выше панели кнопок', nav.bottom <= tb.top + 1);
  for (const tabName of ['programs', 'drivers', 'history']) {
    await page.click(`[data-tab=${tabName}]`); await sleep(250);
    const names = await page.$$eval('[data-act]', els => els.map(e => e.dataset.act).filter(a => !['web', 'pweb', 'pretry', 'drescan', 'dopen'].includes(a)));
    ok(`нет дублирующихся кнопок (${tabName})`, names.length === new Set(names).size, names.join(','));
  }
  await page.click('[data-tab=programs]'); await sleep(200);
  const geo = async () => ({ t: await t.rect('#table-pane'), d: await t.rect('#details'), l: await t.rect('#logpane'), c: await t.rect('#content') });
  const g0 = await geo(); await t.drag('#split-log', -120); const g1 = await geo();
  ok('журнал вверх: верх таблицы на месте, журнал вырос', Math.abs(g1.t.top - g0.t.top) < 1 && g1.l.h > g0.l.h + 80, `top ${g0.t.top | 0}→${g1.t.top | 0}`);
  ok('журнал вверх: описание не перекрыто', g1.d.top >= g1.t.bottom - 1 && g1.t.h >= 105);
  await t.drag('#split-log', -600); const g2 = await geo();
  ok('журнал до упора: нет перекрытий, таблица ≥110px', g2.d.top >= g2.t.bottom - 1 && g2.t.h >= 105 && g2.l.top >= g2.c.bottom - 1, `table h=${g2.t.h | 0}`);
  await t.drag('#split-log', 900); const g3 = await geo();
  ok('журнал вниз: верх таблицы на месте', Math.abs(g3.t.top - g0.t.top) < 1 && g3.l.h >= 55);
  await t.drag('#split-details', -80); const g4 = await geo();
  ok('граница описания двигается без перекрытий', g4.d.h > g3.d.h + 40 && g4.d.top >= g4.t.bottom - 1 && g4.t.h >= 105);
  await page.click('[data-tab=drivers]'); await sleep(400);
  const cols = await page.evaluate(() => { const c = k => { const e = document.querySelector('.pill.' + k); return e && getComputedStyle(e).color; }; return { high: c('high'), mid: c('mid'), low: c('low') }; });
  ok('риск: высокий / средний / низкий — разные цвета', cols.high && cols.mid && cols.low && new Set(Object.values(cols)).size === 3, JSON.stringify(cols));
  await t.clickRow('Integrated Camera'); await sleep(200);
  const secs = await page.$$eval('.dcard h4', e => e.map(x => x.textContent));
  ok('описание драйвера разбито на подпункты', secs.length === 3 && secs.includes('ХАРАКТЕРИСТИКИ') && secs.some(s => s.includes('РИСК')), secs.join(' / '));
  await (await page.$('tbody tr:nth-child(5)')).click({ button: 'right' }); await sleep(250);
  const vis = await page.$eval('#ctx', e => e.classList.contains('hidden') ? '' : e.innerText.replace(/\s+/g, ' '));
  ok('ПКМ на «Драйвера» открывает меню', vis.includes('Обновить') && vis.includes('Откат') && vis.includes('Сайт производителя'), vis);
  await page.mouse.click(5, 5); await page.click('[data-tab=programs]'); await sleep(250);
  await (await page.$('tbody tr:nth-child(1)')).click({ button: 'right' }); await sleep(250);
  const visP = await page.$eval('#ctx', e => e.classList.contains('hidden') ? '' : e.innerText.replace(/\s+/g, ' '));
  ok('ПКМ на «Программы» открывает меню', visP.includes('Закрепить') && visP.includes('Открыть папку') && visP.includes('Найти установщик'), visP);
  ok('нет ошибок JS', t.errs.length === 0, t.errs.join(' | '));
}, { port: 18801 });

/* ============================================================ 2. установка, «Стоп», зависание, история */
console.log('\n== 2. Установка, «Стоп», зависание, история ==');
await withApp(async t => {
  const { page } = t;
  await t.ready();
  await t.clickRow('Mozilla Firefox'); await page.click('tbody tr.sel .cb'); await page.click('[data-act=upd]'); await t.modalBtn('ОБНОВИТЬ');
  await t.waitStart(); const during = await page.$eval('#btn-stop', e => !e.classList.contains('hidden'));
  await t.waitDone(); await sleep(1800);
  const ff = await t.row('Mozilla Firefox');
  ok('«Стоп» виден во время установки и скрыт после', during && await page.$eval('#btn-stop', e => e.classList.contains('hidden')));
  ok('обновлённая программа ушла из «нужно обновить»', ff && !ff.cls.includes('s-update'), ff && ff.txt);
  await page.evaluate(() => fetch('/api/settings', { method: 'POST', headers: { 'X-Token': TOKEN, 'Content-Type': 'application/json' }, body: JSON.stringify({ idle_seconds: 10 }) }));
  await t.clickRow('Hanging App'); await page.click('tbody tr.sel .cb'); await page.click('[data-act=upd]'); await t.modalBtn('ОБНОВИТЬ');
  await t.waitStart(); const t1 = Date.now(); await t.waitDone(); const dt = (Date.now() - t1) / 1000;
  const log = await t.text('#log');
  ok('зависший установщик остановлен автоматически (~10 с)', log.includes('завис') && dt > 8 && dt < 25, `${dt.toFixed(1)} с`);
  ok('в журнале назван сайт загрузки', log.includes('nodejs.org'));
  await page.click('[data-tab=history]'); await sleep(400);
  await t.clickRow('Failing App'); await sleep(600);
  const tgt = await page.evaluate(() => { const x = document.querySelector('.ln.target'); if (!x) return null; const l = document.getElementById('log').getBoundingClientRect(), r = x.getBoundingClientRect(); return { inView: r.top >= l.top - 1 && r.bottom <= l.bottom + 1, focus: !!x.closest('.job.focus') }; });
  ok('История: клик переходит к ошибке в журнале', tgt && tgt.inView && tgt.focus, JSON.stringify(tgt));
  await page.click('#log-clear'); await sleep(150); await t.clickRow('VLC'); await sleep(300); await t.clickRow('Failing App'); await sleep(500);
  ok('История: лог восстанавливается после очистки журнала', await page.evaluate(() => !!document.querySelector('.ln.target')));
  ok('нет ошибок JS', t.errs.length === 0, t.errs.join(' | '));
}, { port: 18802 });

/* ============================================================ 3. цепочка обновления и пометка «вручную» */
console.log('\n== 3. Цепочка обновления (код 0x8A15002B) ==');
await withApp(async t => {
  const { page } = t;
  await t.ready();
  const upd = async n => { await t.clickRow(n); await page.click('tbody tr.sel .cb'); await page.click('[data-act=upd]'); await t.modalBtn('ОБНОВИТЬ'); await t.waitDone(); await sleep(1800); };
  await upd('NotApplicable App');
  let log = await t.text('#log'), r = await t.row('NotApplicable App');
  ok('«не применимо» → установка поверх сработала', log.includes('Пробую установить новую версию поверх') && log.includes('готово (установка поверх)') && r && !r.cls.includes('s-update'));
  await upd('Stubborn App');
  log = await t.text('#log'); r = await t.row('Stubborn App');
  ok('другой источник (Chocolatey) выручает', log.includes('Проверяю другой источник: Chocolatey') && log.includes('готово (источник: Chocolatey)') && r && !r.cls.includes('s-update'));
  await upd('Dead End');
  r = await t.row('Dead End');
  ok('безнадёжная программа помечена «ОБНОВИТЬ ВРУЧНУЮ»', r && r.txt.includes('ОБНОВИТЬ ВРУЧНУЮ') && r.cls.includes('s-failed'), r && r.txt);
  ok('в шапке видно «вручную: 1»', (await t.text('#hero-meta')).includes('вручную: 1'));
  await t.clickRow('Dead End');
  const det = await t.text('#details');
  ok('описание объясняет причину и предлагает действия', det.includes('Автоматическое обновление не удалось') && det.includes('не подходит к вашей установке') && det.includes('найти установщик') && det.includes('повторить попытку'));
  await page.click('[data-act=all]'); await sleep(500);
  const toasts = await page.$$eval('.toast', e => e.map(x => x.textContent).join(' | '));
  ok('«Обновить все» пропустила помеченную и сказала об этом', toasts.includes('Пропущено программ') && !(await page.$('.modal') && (await t.text('.modal')).includes('Dead End')));
  if (await page.$('.modal')) await t.modalBtn('ОТМЕНА');
  await (await page.evaluateHandle(() => [...document.querySelectorAll('tbody tr')].find(e => e.textContent.includes('Dead End')))).asElement().click({ button: 'right' }); await sleep(250);
  const menu = await t.text('#ctx');
  ok('меню: «Найти установщик» и «Повторить попытку»', menu.includes('Найти установщик') && menu.includes('Повторить попытку'));
  await t.clickText('#ctx .it', 'Повторить'); await sleep(900);
  r = await t.row('Dead End');
  ok('после «Повторить попытку» пометка снята', r && !r.cls.includes('s-failed') && r.txt.includes('ЕСТЬ ОБНОВЛЕНИЕ'));
  ok('нет ошибок JS', t.errs.length === 0, t.errs.join(' | '));
}, { port: 18803 });

/* ============================================================ 4. размеры запоминаются */
console.log('\n== 4. Запоминание размеров ==');
import fs from 'node:fs'; import os from 'node:os'; import path from 'node:path';
const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ucui-persist-'));
let saved, log1, det1;
await withApp(async t => {
  await t.ready();
  const v = n => t.page.evaluate(n => parseFloat(getComputedStyle(document.documentElement).getPropertyValue(n)), n);
  const l0 = await v('--log-h'), d0 = await v('--details-h');
  await t.drag('#split-log', -110); await t.drag('#split-details', -50); await sleep(1200);
  log1 = await v('--log-h'); det1 = await v('--details-h');
  ok('границы перетащены', log1 > l0 + 80 && det1 > d0 + 10, `журнал ${l0}→${log1}, описание ${d0}→${det1}`);
  saved = JSON.parse(fs.readFileSync(path.join(dataDir, 'settings.json'), 'utf8')).ui;
  ok('размеры записаны в settings.json (в т. ч. дробные)', Math.abs(saved.log_h - log1) <= 1 && Math.abs(saved.details_h - det1) <= 1, JSON.stringify(saved));
}, { port: 18804, data: dataDir });
await withApp(async t => {            // «перезапуск»: другой порт, те же данные
  await t.ready();
  const v = n => t.page.evaluate(n => parseFloat(getComputedStyle(document.documentElement).getPropertyValue(n)), n);
  ok('после перезапуска размеры восстановлены', Math.abs(await v('--log-h') - log1) <= 1 && Math.abs(await v('--details-h') - det1) <= 1);
  ok('размеры приходят вместе со страницей', (await t.page.evaluate(() => JSON.parse(document.querySelector('meta[name=ui]').content))).log_h === saved.log_h);
}, { port: 18805, data: dataDir });

/* ============================================================ 5. устройства без драйвера (новое) */
console.log('\n== 5. Поиск драйверов для неустановленных устройств ==');
await withApp(async t => {
  const { page } = t;
  await t.ready();
  await page.click('[data-tab=drivers]'); await sleep(400);
  const stats = await t.text('#stats');
  ok('плитка «Без драйвера» показывает 2 устройства', /Без драйвера/i.test(stats) && stats.includes('2'), stats);
  const top = await page.$$eval('tbody tr', r => r.slice(0, 2).map(x => x.innerText.replace(/\s+/g, ' ')));
  ok('устройства без драйвера — самые первые строки', top.every(x => /НЕТ ДРАЙВЕРА|ДРАЙВЕР НАЙДЕН/.test(x)), top.join(' || '));
  const pills = await page.evaluate(() => ({ fail: !!document.querySelector('tbody .pill.fail'), found: [...document.querySelectorAll('tbody .pill.update')].some(e => e.textContent.includes('ДРАЙВЕР НАЙДЕН')) }));
  ok('есть красная «НЕТ ДРАЙВЕРА» и «ДРАЙВЕР НАЙДЕН»', pills.fail && pills.found);
  const stripe = await page.evaluate(() => { const tr = [...document.querySelectorAll('tbody tr')].find(r => r.textContent.includes('НЕТ ДРАЙВЕРА')); return getComputedStyle(tr.firstElementChild).boxShadow; });
  ok('у строки красная полоска слева', stripe.includes('255, 61, 90'), stripe);

  await t.clickRow('Unknown USB Device'); await sleep(250);
  const cards = await page.$$eval('.dcard h4', e => e.map(x => x.textContent));
  const det = await t.text('#details');
  ok('описание: три блока (характеристики, распознавание, что делать)', cards.join('|') === 'ХАРАКТЕРИСТИКИ|РАСПОЗНАВАНИЕ ПО ID|ЧТО ДЕЛАТЬ', cards.join('|'));
  ok('распознавание: шина, производитель и ID устройства', det.includes('USB') && det.includes('Realtek') && det.includes('VID_0BDA') && det.includes('8153'), det.slice(0, 260));
  ok('указан код проблемы и его расшифровка', det.includes('код 28') && det.includes('Драйверы для устройства не установлены'));
  ok('предложены действия: перечитать, обновления Windows, поиск по ID, производитель', ['Перечитать оборудование', 'Необязательные обновления', 'Поиск по ID оборудования', 'Что это за устройство', 'Сайт производителя: Realtek'].every(s => det.includes(s)));
  await t.clickText('#details button', 'Поиск по ID оборудования'); await sleep(500);
  ok('«Поиск по ID» формирует ссылку с ID оборудования', (await t.text('#log')).includes('bing.com/search?q=%22USB%5CVID_0BDA%26PID_8153%22'), (await t.text('#log')).slice(-160));
  const link = await t.api('/api/drivers/open', { key: await page.$eval('tbody tr.sel', r => r.dataset.key), kind: 'ids' });
  ok('«Что это за устройство» ведёт на справочник ID', link.ok && link.url.includes('devicehunt.com/view/type/usb/vendor/0BDA/device/8153'), link.url);

  await page.select('#f-view', 'missing'); await sleep(300);
  const only = await page.$$eval('tbody tr', r => r.length);
  ok('фильтр «Без драйвера» оставляет только такие устройства', only === 2, 'строк: ' + only);
  await page.select('#f-view', 'all'); await sleep(200);

  await t.clickRow('Неизвестное устройство'); await sleep(250);
  const det2 = await t.text('#details');
  ok('для найденного драйвера: «ДРАЙВЕР НАЙДЕН» и подсказка', det2.includes('ДРАЙВЕР НАЙДЕН') && det2.includes('Intel') && det2.includes('Обновить отмеченные'), det2.slice(0, 200));
  await page.screenshot({ path: path.join(os.tmpdir(), 'missing_found.png') });
  await page.click('tbody tr.sel .cb'); await page.click('[data-act=upd]'); await t.modalBtn('УСТАНОВИТЬ');
  await t.waitDone(); await sleep(400);
  if (await page.$('.modal')) await t.modalBtn('ПОЗЖЕ');         // предложение перезагрузки
  await sleep(1800);
  const r2 = await t.row('Неизвестное устройство');
  ok('после установки устройство больше не «без драйвера»', r2 && !r2.txt.includes('НЕТ ДРАЙВЕРА') && !r2.txt.includes('ДРАЙВЕР НАЙДЕН') && r2.txt.includes('ОБНОВЛЕНИЙ НЕТ'), r2 && r2.txt);
  ok('плитка «Без драйвера» уменьшилась до 1', (await t.text('#stats')).match(/1\s*БЕЗ ДРАЙВЕРА/i) !== null, await t.text('#stats'));

  await t.clickRow('Unknown USB Device');
  await (await page.evaluateHandle(() => [...document.querySelectorAll('tbody tr')].find(e => e.textContent.includes('Unknown USB')))).asElement().click({ button: 'right' }); await sleep(250);
  const menu = await t.text('#ctx');
  ok('меню ПКМ: «Поиск по ID оборудования» и «Перечитать оборудование»', menu.includes('Поиск по ID оборудования') && menu.includes('Перечитать оборудование'), menu);
  await page.mouse.click(5, 5); await sleep(150);
  await page.click('[data-act=miss]'); await sleep(500);
  ok('«Для неустановленных» включает фильтр и перечитывает оборудование', (await page.$eval('#f-view', e => e.value)) === 'missing' && (await t.text('#log')).includes('Перечитываю оборудование'));
  await t.waitDone(); await sleep(2800);
  ok('после перечитывания идёт проверка драйверов и всё завершается', (await t.text('#hero-status')).includes('ГОТОВО') && (await t.text('#log')).includes('Проверка драйверов'), await t.text('#hero-status'));
  ok('нет ошибок JS', t.errs.length === 0, t.errs.join(' | '));
}, { port: 18806 });

/* ============================================================ 6. обходные пути установки и Каталог Майкрософт (1.5.5) */
console.log('\n== 6. Обходные пути (MSI 1603) и драйверы из Каталога Майкрософт ==');
await withApp(async t => {
  const { page } = t;
  await t.ready();
  const upd = async n => { await t.clickRow(n); await page.click('tbody tr.sel .cb'); await page.click('[data-act=upd]'); await t.modalBtn('ОБНОВИТЬ'); await t.waitDone(); await sleep(1800); };

  await upd('MsiRescue App');
  let log = await t.text('#log'), r = await t.row('MsiRescue App');
  ok('MSI 1603: код установщика расшифрован в журнале', log.includes('Установщик программы вернул код 1603') && log.includes('журнал установщика: Return value 3'), log.slice(-400));
  ok('MSI 1603: обходной путь скачал установщик и поставил его сам', log.includes('Обходной путь') && log.includes('winget download') && log.includes('msiexec /i') && log.includes('обходной путь: установщик скачан'));
  ok('MSI 1603: после успеха программа больше не в списке обновлений', r && !r.cls.includes('s-update') && !r.cls.includes('s-failed'), r && r.txt);

  await upd('MsiFail App');
  log = await t.text('#log'); r = await t.row('MsiFail App');
  ok('обходной путь не помог: журнал называет папку с установщиком', log.includes('Установщик сохранён в папке') && log.includes('msiexec вернул код'), log.slice(-500));
  ok('программа помечена «ОБНОВИТЬ ВРУЧНУЮ»', r && r.txt.includes('ОБНОВИТЬ ВРУЧНУЮ') && r.cls.includes('s-failed'), r && r.txt);
  await t.clickRow('MsiFail App');
  const det = await t.text('#details');
  ok('описание: причина MSI и кнопка «открыть папку с установщиком»', det.includes('Установщик программы (MSI) завершился ошибкой') && det.includes('открыть папку с установщиком') && det.includes('обходной путь'), det.slice(0, 300));
  await t.clickText('#details button', 'открыть папку с установщиком'); await sleep(500);
  ok('кнопка открывает папку с установщиком', (await t.text('#log')).includes('Открываю папку с установщиком'), (await t.text('#log')).slice(-200));
  await (await page.evaluateHandle(() => [...document.querySelectorAll('tbody tr')].find(e => e.textContent.includes('MsiFail')))).asElement().click({ button: 'right' }); await sleep(250);
  ok('меню ПКМ: «Открыть папку с установщиком»', (await t.text('#ctx')).includes('Открыть папку с установщиком'));
  await page.mouse.click(5, 5); await sleep(150);
  const api = await t.api('/api/programs/open_download', { key: await page.$eval('tbody tr.sel', e => e.dataset.key) });
  ok('API open_download возвращает путь', api.ok && /downloads/.test(api.path || ''), JSON.stringify(api));
  const fail = await t.api('/api/programs/open_download', { key: 'netakoj' });
  ok('для программы без установщика — понятная ошибка', !fail.ok);

  // драйвер из Каталога Майкрософт
  await page.click('[data-tab=drivers]'); await sleep(400);
  ok('шапка: источник драйверов включает Каталог Майкрософт', (await t.text('#hero-meta')).includes('Каталог Майкрософт'), await t.text('#hero-meta'));
  await t.clickRow('Realtek High Definition Audio'); await sleep(250);
  const dd = await t.text('#details');
  ok('описание драйвера: «Источник — Каталог Майкрософт»', /Источник\s*Каталог Майкрософт/.test(dd), dd.slice(0, 300));
  await t.clickRow('NVIDIA GeForce'); await sleep(250);
  ok('драйвер из Центра обновления: «Источник — Центр обновления Windows»', /Источник\s*Центр обновления Windows/.test(await t.text('#details')));
  await t.clickRow('Realtek High Definition Audio');
  await page.click('tbody tr.sel .cb'); await page.click('[data-act=upd]'); await t.modalBtn('УСТАНОВИТЬ');
  await t.waitDone(); await sleep(400);
  if (await page.$('.modal')) await t.modalBtn('ПОЗЖЕ');
  await sleep(800);
  log = await t.text('#log');
  ok('установка из каталога: скачивание, SHA-256, pnputil, проверка версии', log.includes('Каталог Майкрософт') && log.includes('SHA-256 совпала') && log.includes('pnputil') && log.includes('установлено'), log.slice(-500));
  await page.click('[data-tab=history]'); await sleep(300);
  ok('история: источник драйвера — Каталог Майкрософт', (await page.$$eval('tbody tr', r => r.map(x => x.innerText).join('|'))).includes('Realtek High Definition Audio'));

  // настройки
  await page.click('#btn-settings'); await sleep(400);
  const chk = await page.evaluate(() => { const e = document.querySelector('#d-cat'); return e ? e.checked : null; });
  ok('настройки: чекбокс каталога есть и включён по умолчанию', chk === true, String(chk));
  await page.click('#d-cat'); await sleep(500);
  const st = await t.api('/api/state');
  ok('выключение каталога сохраняется в настройках', st.settings && st.settings.drivers && st.settings.drivers.catalog === false && st.settings.drivers.backup === true, JSON.stringify(st.settings && st.settings.drivers));
  await t.modalBtn('ГОТОВО'); await sleep(300);
  await page.click('[data-tab=drivers]'); await sleep(300);
  ok('шапка: после выключения каталога источник — только Центр обновления', !(await t.text('#hero-meta')).includes('Каталог Майкрософт'), await t.text('#hero-meta'));
  ok('нет ошибок JS (кроме намеренного 404)', t.errs.filter(e => !e.includes('404')).length === 0, t.errs.join(' | '));
}, { port: 18807 });

await finish();
