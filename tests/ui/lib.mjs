import chromium from '@sparticuz/chromium';
import puppeteer from 'puppeteer-core';
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

export const sleep = ms => new Promise(r => setTimeout(r, ms));
export const BIN = process.env.UC_BIN || '/tmp/ucbin';
export const results = [];

export function ok(name, cond, info = '') {
  results.push(!!cond);
  console.log((cond ? 'PASS ' : 'FAIL ') + name + (info ? '  — ' + info : ''));
}

let browserP = null;
export async function browser() {
  browserP ||= puppeteer.launch({ args: [...chromium.args, '--no-sandbox'], executablePath: await chromium.executablePath(), headless: 'shell' });
  return browserP;
}

/** Запускает демо-сервер программы на свободном порту и открывает страницу. */
export async function withApp(fn, { port, data, args = [], w = 1320, h = 900 } = {}) {
  data ||= fs.mkdtempSync(path.join(os.tmpdir(), 'ucui-'));
  const proc = spawn(BIN, ['--demo', '--no-window', '--port', String(port), '--data', data, ...args], { stdio: 'ignore', detached: true });
  await sleep(1300);
  const b = await browser();
  const page = await b.newPage();
  await page.setViewport({ width: w, height: h });
  const errs = [];
  page.on('pageerror', e => errs.push('PAGEERR ' + e.message));
  page.on('console', m => { if (m.type() === 'error') errs.push('CONSOLE ' + m.text()); });
  await page.goto(`http://127.0.0.1:${port}/`, { waitUntil: 'domcontentloaded' });
  const t = {
    page, errs, data, port,
    text: sel => page.$eval(sel, e => e.innerText.replace(/\s+/g, ' ').trim()),
    rect: sel => page.$eval(sel, e => { const r = e.getBoundingClientRect(); return { top: r.top, bottom: r.bottom, left: r.left, right: r.right, h: r.height, x: (r.left + r.right) / 2, y: (r.top + r.bottom) / 2 }; }),
    clickText: async (sel, txt) => { const h = await page.evaluateHandle((s, x) => [...document.querySelectorAll(s)].find(e => e.textContent.includes(x)), sel, txt); await h.asElement().click(); },
    clickRow: async n => { await t.clickText('tbody tr', n); await sleep(150); },
    modalBtn: async txt => { await page.waitForSelector('.modal .mfoot .neo'); await t.clickText('.modal .mfoot .neo', txt); },
    row: n => page.evaluate(n => { const r = [...document.querySelectorAll('tbody tr')].find(e => e.textContent.includes(n)); return r ? { cls: r.className, txt: r.innerText.replace(/\s+/g, ' ') } : null; }, n),
    waitStart: () => page.waitForFunction(() => !document.getElementById('btn-stop').classList.contains('hidden'), { timeout: 8000 }).catch(() => { }),
    waitDone: async () => { await t.waitStart(); await page.waitForFunction(() => document.getElementById('btn-stop').classList.contains('hidden') && !document.querySelector('.hero-status.busy'), { timeout: 45000 }); await sleep(400); },
    drag: async (sel, dy) => { const r = await t.rect(sel); await page.mouse.move(r.x, r.y); await page.mouse.down(); await page.mouse.move(r.x, r.y + dy / 2, { steps: 6 }); await page.mouse.move(r.x, r.y + dy, { steps: 6 }); await page.mouse.up(); await sleep(150); },
    api: (p, body) => page.evaluate(async (p, body) => { const r = await fetch(p, { method: body === undefined ? 'GET' : 'POST', headers: { 'X-Token': TOKEN, 'Content-Type': 'application/json' }, body: body === undefined ? undefined : JSON.stringify(body) }); return r.json(); }, p, body),
    ready: async () => {                          // автопроверка при старте (демо)
      await sleep(3800);
      if (await page.$('[data-tab=overview].active')) await page.click('[data-tab=programs]');
    },
    shot: name => page.screenshot({ path: path.join(os.tmpdir(), name + '.png') }),
  };
  try { return await fn(t); }
  finally { await page.close().catch(() => { }); try { process.kill(-proc.pid, 'SIGKILL'); } catch { } }
}

export async function finish() {
  const b = await browser(); await b.close();
  const pass = results.filter(Boolean).length;
  console.log(`\nИТОГО: ${pass}/${results.length} пройдено`);
  process.exit(pass === results.length ? 0 : 1);
}
