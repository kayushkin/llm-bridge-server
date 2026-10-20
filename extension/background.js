// The service worker does the network calls, since a content script's fetch is
// held to the page's CORS rules and this one's is not. It also reloads the
// extension when the files on disk are newer than the ones running.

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

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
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
