// The service worker does the network calls, since a content script's fetch is
// held to the page's CORS rules and this one's is not. It chooses the one
// Messages tab that bridges and ticks it every few seconds, since its timers
// are not slowed the way a hidden tab's are. It reloads the extension when the
// files on disk are newer than the ones running, and it types replies through
// Chrome's debugger, because the page ignores input a script makes. Once a
// minute it opens a Messages tab if there is none, and tells the server
// whether one is bridging.

const TICK_MILLISECONDS = 5000;

async function readPackagedFile(name) {
  const response = await fetch(chrome.runtime.getURL(name), { cache: 'no-store' });
  if (!response.ok) throw new Error(`${name}: ${response.status}`);
  return response.text();
}

async function callServer(path, method, body) {
  const config = JSON.parse(await readPackagedFile('config.json'));
  const token = (await readPackagedFile('token.txt')).trim();
  const response = await fetch(config.server_base_url + path, {
    method,
    headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await response.text();
  let json = null;
  try { json = text ? JSON.parse(text) : null; } catch (e) { json = null; }
  return { ok: response.ok, status: response.status, json, text: json ? '' : text.slice(0, 500) };
}

async function reloadIfFilesChanged() {
  const onDisk = JSON.parse(await readPackagedFile('manifest.json')).version;
  const running = chrome.runtime.getManifest().version;
  if (onDisk !== running) {
    console.log(`files on disk are version ${onDisk}, running ${running}: reloading`);
    chrome.runtime.reload();
  }
}

// withDebugger attaches Chrome's debugger to the tab for one call and detaches
// after. Input sent this way reaches the page as real input (isTrusted), which
// a content script's synthetic events do not (2026-10-20: the page ignored a
// script's click on Send and its Enter key). Chrome shows a "started debugging"
// bar while it is attached.
async function withDebugger(tabId, work) {
  const target = { tabId };
  await chrome.debugger.attach(target, '1.3');
  try {
    // The tab is usually not in front; without this, key events can miss it.
    await chrome.debugger.sendCommand(target, 'Emulation.setFocusEmulationEnabled', { enabled: true });
    return await work((method, params) => chrome.debugger.sendCommand(target, method, params));
  } finally {
    await chrome.debugger.detach(target);
  }
}

// realInput carries out one input request from the content script: insert text
// into the element that has focus, or click a point in the tab.
async function realInput(tabId, request) {
  return withDebugger(tabId, async (send) => {
    if (request.action === 'insert-text') {
      await send('Input.insertText', { text: request.text });
    } else if (request.action === 'click') {
      const point = { x: request.x, y: request.y, button: 'left', clickCount: 1 };
      await send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: request.x, y: request.y });
      await send('Input.dispatchMouseEvent', { type: 'mousePressed', ...point });
      await send('Input.dispatchMouseEvent', { type: 'mouseReleased', ...point });
    } else {
      throw new Error(`unknown input action ${request.action}`);
    }
  });
}

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (message.kind === 'real-input') {
    realInput(sender.tab.id, message)
      .then(() => sendResponse({ ok: true }))
      .catch((error) => sendResponse({ ok: false, text: String(error) }));
    return true;
  }
  if (message.kind === 'server') {
    callServer(message.path, message.method, message.body)
      .then(sendResponse)
      .catch((error) => sendResponse({ ok: false, status: 0, json: null, text: String(error) }));
    return true;
  }
  return false;
});

// After an update the content script in the open tab belongs to the old
// extension and can no longer reach this one, so reload the tab.
chrome.runtime.onInstalled.addListener(async () => {
  for (const tab of await chrome.tabs.query({ url: 'https://messages.google.com/*' })) {
    chrome.tabs.reload(tab.id);
  }
});

// --- Choosing the tab that bridges -------------------------------------------

// Every Messages tab connects a port and says whether it shows the
// conversation list. The first ready one, in the order they connected, is
// chosen; when it goes (closed, reloaded, discarded, or showing Google's "Use
// Messages for web here?" prompt), the next ready one is. Two tabs used to
// bridge at once, and one of them could take the Messages session from the
// other.
const tabs = []; // { port, ready }, in the order they connected
let chosenPort = null;

function choose() {
  const next = tabs.find((tab) => tab.ready)?.port || null;
  if (next === chosenPort) return;
  if (chosenPort) chosenPort.postMessage({ kind: 'chosen', chosen: false });
  chosenPort = next;
  if (chosenPort) chosenPort.postMessage({ kind: 'chosen', chosen: true });
}

chrome.runtime.onConnect.addListener((port) => {
  if (port.name !== 'messages-tab') return;
  const tab = { port, ready: false };
  tabs.push(tab);
  port.onMessage.addListener((message) => {
    if (message.kind !== 'ready') return;
    tab.ready = message.ready;
    if (!message.ready && chosenPort === port) {
      port.postMessage({ kind: 'chosen', chosen: false });
      chosenPort = null;
    }
    choose();
  });
  port.onDisconnect.addListener(() => {
    tabs.splice(tabs.indexOf(tab), 1);
    if (chosenPort === port) chosenPort = null;
    choose();
  });
});

setInterval(() => {
  reloadIfFilesChanged().catch((error) => console.error('reload check failed', error));
  if (chosenPort) chosenPort.postMessage({ kind: 'tick' });
}, TICK_MILLISECONDS);

// --- Keeping a Messages tab open ---------------------------------------------

// With no Messages tab nothing reads texts, and nothing used to say so: from
// 2026-11-16 to 2026-12-25 none arrived. An alarm wakes this worker once a
// minute even when it has gone idle for want of a tab.
const TAB_CHECK_ALARM = 'check-messages-tab';
const MESSAGES_PAGE = 'https://messages.google.com/web/conversations';

// A minute's delay lets Chrome restore its own tabs first after it starts.
chrome.alarms.get(TAB_CHECK_ALARM).then((alarm) => {
  if (!alarm) chrome.alarms.create(TAB_CHECK_ALARM, { delayInMinutes: 1, periodInMinutes: 1 });
});
chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name !== TAB_CHECK_ALARM) return;
  checkMessagesTab().catch((error) => console.error('tab check failed', error));
});

async function checkMessagesTab() {
  const report = await keepMessagesTab();
  const answer = await callServer('/extension/tab-report', 'PUT', { report });
  if (!answer.ok) throw new Error(`tab report: ${answer.status} ${answer.text}`);
}

// keepMessagesTab opens a Messages tab if there is none, wakes one Chrome put
// to sleep, and says in words what the tab is doing.
async function keepMessagesTab() {
  const open = await chrome.tabs.query({ url: 'https://messages.google.com/*' });
  if (open.length === 0) {
    if ((await chrome.windows.getAll({ windowTypes: ['normal'] })).length === 0) await chrome.windows.create({ url: MESSAGES_PAGE, focused: false });
    else await chrome.tabs.create({ url: MESSAGES_PAGE, pinned: true, active: false });
    return 'no Messages tab was open; opened one';
  }
  for (const tab of open) {
    // Chrome's Memory Saver would otherwise unload a tab nobody looks at.
    if (tab.autoDiscardable) await chrome.tabs.update(tab.id, { autoDiscardable: false });
    if (tab.discarded) await chrome.tabs.reload(tab.id);
  }
  if (chosenPort) return 'a tab is bridging';
  // The first two parts of the path name the page; the third is a conversation.
  const pages = open.map((tab) => new URL(tab.url || tab.pendingUrl).pathname.split('/').slice(0, 3).join('/'));
  return `no tab shows the conversation list; open: ${pages.join(', ')}. At /web/welcome or /web/authentication the phone must be paired again`;
}
