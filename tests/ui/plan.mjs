// Windows smoke test. Set UC_BIN and UC_BROWSER to override executable paths.
import { spawn } from 'node:child_process';
import { mkdtempSync, readFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createServer } from 'node:net';
import assert from 'node:assert/strict';

const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(fn, timeout = 30000) {
  const end = Date.now() + timeout;
  while (Date.now() < end) {
    try { const v = await fn(); if (v) return v; } catch {}
    await sleep(250);
  }
  throw Error('Timed out waiting for test state');
}
const port = await new Promise(r => {
  const s = createServer(); s.listen(0, '127.0.0.1', () => { const p = s.address().port; s.close(() => r(p)); });
});
const root = mkdtempSync(join(tmpdir(), 'uc-plan-'));
const app = spawn(process.env.UC_BIN || fileURLToPath(new URL('../../UpdateChecker-Portable-v1.6.0.exe', import.meta.url)),
  ['--demo','--no-window','--port',String(port),'--data',join(root,'data')], { windowsHide:true, stdio:'ignore' });
let browser, ws;
try {
  const url = 'http://127.0.0.1:' + port;
  await until(async () => (await fetch(url)).ok);
  browser = spawn(process.env.UC_BROWSER || 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
    ['--headless=new','--disable-gpu','--no-first-run','--remote-debugging-port=0','--user-data-dir=' + join(root,'browser')],
    { windowsHide:true, stdio:'ignore' });
  const debugPort = await until(() => readFileSync(join(root,'browser','DevToolsActivePort'),'utf8').split('\n')[0]);
  const target = await (await fetch('http://127.0.0.1:' + debugPort + '/json/new?' + encodeURIComponent(url), {method:'PUT'})).json();
  ws = new WebSocket(target.webSocketDebuggerUrl);
  await until(() => ws.readyState === WebSocket.OPEN);
  let seq = 0;
  const pending = new Map();
  ws.onmessage = e => { const m = JSON.parse(e.data); if (pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); } };
  const evaluate = expression => new Promise((resolve, reject) => {
    const id = ++seq;
    pending.set(id, m => m.error || m.result?.exceptionDetails ? reject(Error(JSON.stringify(m))) : resolve(m.result?.result?.value));
    ws.send(JSON.stringify({id,method:'Runtime.evaluate',params:{expression,returnByValue:true,awaitPromise:true}}));
  });
  await until(() => evaluate("!!(typeof S !== 'undefined' && S && !S.task)"));
  await evaluate("document.querySelector('[data-act=all]').click()");
  await until(() => evaluate("!!document.querySelector('.plan-row')"));
  const count = await evaluate("document.querySelectorAll('.plan-row').length");
  assert(count > 1);
  assert(await evaluate("document.querySelector('.plan-row').innerText.includes('Риск')"));
  await evaluate("document.querySelector('.mfoot button').click()");
  await evaluate("document.querySelector('[data-tab=history]').click()");
  await until(() => evaluate("!!(S && !S.task && document.querySelector('[data-act=snapshots]:not(:disabled)'))"));
  await evaluate("document.querySelector('[data-act=snapshots]').click()");
  await until(() => evaluate("!!document.querySelector('.modal')"));
  assert(await evaluate("document.querySelector('.modal').textContent.includes('Снимки')"));
  console.log('PASS: update plan and snapshots dialogs');
} finally {
  ws?.close(); browser?.kill(); app.kill();
}
