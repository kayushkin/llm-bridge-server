// The service worker does the network calls, since a content script's fetch is
// held to the page's CORS rules and this one's is not. It reloads the extension
// when the files on disk are newer than the ones running, and it types replies
// through Chrome's debugger, because the page ignores input a script makes.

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

const ENTER = { key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13 };

// realInput carries out one input request from the content script into the
// element that has focus in the tab: insert text, press Enter, or click a point.
async function realInput(tabId, request) {
  return withDebugger(tabId, async (send) => {
    if (request.action === 'insert-text') {
      await send('Input.insertText', { text: request.text });
    } else if (request.action === 'press-enter') {
      await send('Input.dispatchKeyEvent', { type: 'keyDown', ...ENTER, text: '\r', unmodifiedText: '\r' });
      await send('Input.dispatchKeyEvent', { type: 'keyUp', ...ENTER });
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
  if (message.kind === 'tick') {
    reloadIfFilesChanged().then(() => sendResponse({ ok: true }), (error) => sendResponse({ ok: false, text: String(error) }));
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
