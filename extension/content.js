// Runs in the Google Messages for web tab. Every few seconds it sends the
// operator's queued replies, then reads any conversation whose entry in the
// list changed and sends the server the messages it has not seen.
//
// It never opens a conversation that holds unread messages unless the server
// allows it for that conversation (GET /extension/policy), and it goes back to
// the conversation list after each pass, so no conversation stays open while
// new messages arrive. page_visibility.js tells the page it is hidden.
//
// It reads only what the page shows. The selectors are the page's own
// data-e2e-* test attributes and mws-* element names, measured on 2026-10-20;
// when Google changes the page, these are what break.

const TICK_MILLISECONDS = 5000;
const SETTLE_MILLISECONDS = 1500;
const OPEN_TIMEOUT_MILLISECONDS = 15000;
const SEND_CONFIRM_TIMEOUT_MILLISECONDS = 30000;
const CONVERSATIONS_READ_PER_TICK = 3;
// A conversation that opens but shows no dated messages is tried on this many
// passes before it is left alone until its list entry changes.
const EMPTY_READ_ATTEMPTS = 3;

const readSignatureByConversation = new Map();
const emptyReadAttemptsByConversation = new Map();
let reportedNamesSignature = '';
let busy = false;
let stopped = false;

const sleep = (milliseconds) => new Promise((resolve) => setTimeout(resolve, milliseconds));

async function waitFor(condition, timeoutMilliseconds) {
  const deadline = Date.now() + timeoutMilliseconds;
  while (Date.now() < deadline) {
    const value = condition();
    if (value) return value;
    await sleep(200);
  }
  return null;
}

function sendToBackground(message) {
  return new Promise((resolve, reject) => {
    try {
      chrome.runtime.sendMessage(message, (answer) => {
        if (chrome.runtime.lastError) reject(new Error(chrome.runtime.lastError.message));
        else resolve(answer);
      });
    } catch (error) {
      // "Extension context invalidated": the extension was reloaded under us.
      stopped = true;
      reject(error);
    }
  });
}

async function server(path, method = 'GET', body = undefined) {
  const answer = await sendToBackground({ kind: 'server', path, method, body });
  if (!answer || !answer.ok) {
    const detail = answer ? `${answer.status} ${answer.json ? JSON.stringify(answer.json) : answer.text}` : 'no answer';
    throw new Error(`${method} ${path}: ${detail}`);
  }
  return answer.json;
}

function report(level, message) {
  console[level === 'error' ? 'error' : 'log']('[gmessages bridge]', message);
  server('/extension/log', 'POST', { level, message }).catch((error) => console.error('[gmessages bridge] log failed', error));
}

// --- Reading the page -------------------------------------------------------

function conversationIDFromPath(path) {
  const match = /\/web\/conversations\/([^/?#]+)/.exec(path || '');
  if (!match || match[1] === 'new') return '';
  return match[1];
}

function conversationListItems() {
  return [...document.querySelectorAll('a[data-e2e-conversation]')].map((element) => ({
    conversationID: conversationIDFromPath(element.getAttribute('href')),
    name: (element.querySelector('[data-e2e-conversation-name]')?.textContent || '').trim(),
    signature: element.innerText.trim(),
    unread: element.getAttribute('data-e2e-is-unread') === 'true',
    element,
  })).filter((item) => item.conversationID && item.name);
}

function openConversationID() {
  return conversationIDFromPath(location.pathname);
}

const MONTH_DATE_TIME = /(?:Sent|Received) on ([A-Z][a-z]+ \d{1,2}, \d{4}) at (\d{1,2}:\d{2}\s?[AP]M)/;

// The part's label reads "Kat said: hi. Received on October 18, 2026 at 3:55 PM."
// or "You sent an image. Sent on …". The time is in the Mac's time zone, to
// the minute, which is all the page gives.
function labelFacts(label) {
  const sender = /^(.*?) (?:said:|sent )/.exec(label);
  const when = MONTH_DATE_TIME.exec(label);
  const timestamp = when ? Date.parse(`${when[1]} ${when[2]}`) : NaN;
  return { label, senderLabel: sender ? sender[1] : '', timestampMilliseconds: Number.isFinite(timestamp) ? timestamp : 0 };
}

function messageTextOf(partElement) {
  const content = partElement.querySelector('mws-message-part-content');
  if (!content) return null;
  const copy = content.cloneNode(true);
  copy.querySelectorAll('mws-link-preview-decorator').forEach((preview) => preview.remove());
  return copy.textContent.trim();
}

// readOpenConversation returns the messages the page shows, oldest first,
// leaving out any whose label has no date yet (still sending).
function readOpenConversation() {
  const messages = [];
  for (const wrapper of document.querySelectorAll('mws-message-wrapper[msg-id]')) {
    const messageID = wrapper.getAttribute('msg-id');
    const outgoing = wrapper.getAttribute('is-outgoing') === 'true';
    const parts = [];
    let facts = null;
    for (const router of wrapper.querySelectorAll('mws-message-part-router')) {
      const part = router.firstElementChild;
      if (!part) continue;
      const tag = part.tagName.toLowerCase();
      const label = part.getAttribute('aria-label') || '';
      if (!facts && label) facts = labelFacts(label);
      if (tag === 'mws-text-message-part') {
        const text = messageTextOf(part);
        parts.push(text === null ? { kind: 'unsupported', description: `a text part the bridge could not read (${label})` } : { kind: 'text', text });
      } else if (tag === 'mws-image-message-part') {
        const image = part.querySelector('img');
        parts.push(image && image.src ? { kind: 'image', source: image.src } : { kind: 'unsupported', description: `an image the page had not loaded (${label})` });
      } else {
        parts.push({ kind: 'unsupported', description: `${tag}: ${label}` });
      }
    }
    if (!facts || !facts.timestampMilliseconds || parts.length === 0) continue;
    messages.push({
      message_id: messageID,
      outgoing,
      sender_label: outgoing ? '' : facts.senderLabel,
      timestamp_ms: facts.timestampMilliseconds,
      parts,
      page_label: facts.label,
    });
  }
  return messages;
}

async function imageAsBase64(source) {
  const response = await fetch(source);
  if (!response.ok) throw new Error(`image fetch ${response.status}`);
  const blob = await response.blob();
  const dataURL = await new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result);
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(blob);
  });
  return { mime_type: blob.type, data_base64: String(dataURL).split(',', 2)[1] };
}

async function withImageBytes(message) {
  const parts = [];
  for (const part of message.parts) {
    if (part.kind !== 'image') { parts.push(part); continue; }
    try {
      parts.push({ kind: 'image', ...(await imageAsBase64(part.source)) });
    } catch (error) {
      parts.push({ kind: 'unsupported', description: `an image the bridge could not read: ${error.message}` });
    }
  }
  return { ...message, parts };
}

async function returnToConversationList() {
  if (!openConversationID()) return;
  const listLink = document.querySelector('a[data-e2e-messages-title]');
  if (!listLink) throw new Error('no link back to the conversation list');
  listLink.click();
  if (!(await waitFor(() => !openConversationID(), OPEN_TIMEOUT_MILLISECONDS))) throw new Error('the conversation list did not come back');
}

async function openConversation(item) {
  if (openConversationID() === item.conversationID) return true;
  item.element.click();
  const opened = await waitFor(() => openConversationID() === item.conversationID && document.querySelector('[data-e2e-messages-list-content]'), OPEN_TIMEOUT_MILLISECONDS);
  if (!opened) return false;
  await sleep(SETTLE_MILLISECONDS);
  return true;
}

// sendUnknownMessages posts the open conversation's messages the server has not
// seen. Messages with images go one at a time, since they are large.
async function sendUnknownMessages(conversationID, conversationName) {
  const messages = readOpenConversation();
  if (messages.length === 0) return 0;
  const { unknown } = await server('/extension/messages/unknown', 'POST', { message_ids: messages.map((message) => message.message_id) });
  const unknownIDs = new Set(unknown);
  const fresh = messages.filter((message) => unknownIDs.has(message.message_id));
  let batch = [];
  const flush = async () => {
    if (batch.length === 0) return;
    await server('/extension/messages', 'POST', { conversation_id: conversationID, conversation_name: conversationName, messages: batch });
    batch = [];
  };
  for (const message of fresh) {
    const hasImage = message.parts.some((part) => part.kind === 'image');
    if (hasImage) {
      await flush();
      batch = [await withImageBytes(message)];
      await flush();
    } else {
      batch.push(message);
      if (batch.length >= 25) await flush();
    }
  }
  await flush();
  return fresh.length;
}

async function readChangedConversations(items, readWhileUnread) {
  let read = 0;
  for (const item of items) {
    if (read >= CONVERSATIONS_READ_PER_TICK) break;
    if (readSignatureByConversation.get(item.conversationID) === item.signature) continue;
    if (item.unread && !readWhileUnread.has(item.conversationID)) continue;
    read++;
    if (!(await openConversation(item))) {
      // Not tried again until its list entry changes, so one conversation
      // that will not open cannot take a slot on every pass.
      readSignatureByConversation.set(item.conversationID, item.signature);
      report('error', `could not open conversation ${item.conversationID} (${item.name}); skipping it until its list entry changes`);
      continue;
    }
    // A large conversation can take longer than the settle time to draw its
    // messages. Reading it then finds nothing, and marking it read would skip
    // its new messages until the next one arrives (2026-11-03: a conversation
    // of 700+ messages lost four this way, with nothing logged).
    if (!(await waitFor(() => readOpenConversation().length > 0, OPEN_TIMEOUT_MILLISECONDS))) {
      const attempts = (emptyReadAttemptsByConversation.get(item.conversationID) || 0) + 1;
      const wrappers = document.querySelectorAll('mws-message-wrapper[msg-id]').length;
      if (attempts < EMPTY_READ_ATTEMPTS) {
        emptyReadAttemptsByConversation.set(item.conversationID, attempts);
        report('error', `conversation ${item.conversationID} (${item.name}) opened but showed no dated messages (${wrappers} message elements) after ${OPEN_TIMEOUT_MILLISECONDS / 1000}s; trying again next pass (${attempts} of ${EMPTY_READ_ATTEMPTS})`);
      } else {
        emptyReadAttemptsByConversation.delete(item.conversationID);
        readSignatureByConversation.set(item.conversationID, item.signature);
        report('error', `conversation ${item.conversationID} (${item.name}) opened but showed no dated messages (${wrappers} message elements) on ${EMPTY_READ_ATTEMPTS} passes; skipping it until its list entry changes`);
      }
      continue;
    }
    emptyReadAttemptsByConversation.delete(item.conversationID);
    const posted = await sendUnknownMessages(item.conversationID, item.name);
    readSignatureByConversation.set(item.conversationID, item.signature);
    if (posted > 0) console.log('[gmessages bridge]', `${item.name}: sent ${posted} new messages`);
  }
}

// --- Sending the operator's replies ----------------------------------------

// The page keeps a message box for many conversations in the DOM at once, and
// all of them have layout boxes (2026-10-26: 185 counted as visible by their
// client rects). The one a person would type into is the one on top at its own
// center, inside the window, so only that counts. Anything but exactly one is
// an error.
function onScreen(element) {
  const rect = element.getBoundingClientRect();
  if (rect.width === 0 || rect.height === 0) return false;
  const x = rect.left + rect.width / 2;
  const y = rect.top + rect.height / 2;
  if (x < 0 || y < 0 || x >= window.innerWidth || y >= window.innerHeight) return false;
  const top = document.elementFromPoint(x, y);
  return Boolean(top) && (top === element || element.contains(top) || top.contains(element));
}

function onScreenOnly(selector, what) {
  const found = [...document.querySelectorAll(selector)].filter(onScreen);
  if (found.length !== 1) throw new Error(`expected one ${what} on screen, found ${found.length}`);
  return found[0];
}

function messageBox() {
  return onScreenOnly('div[contenteditable="true"][data-e2e-message-input-box]', 'message box');
}

function sendButton() {
  return onScreenOnly('button[data-e2e-send-text-button]', 'Send button');
}

// sendControlsState describes the boxes and Send buttons, for the log when a
// send cannot be confirmed: how many there are, and every one on screen.
function sendControlsState() {
  const describe = (element) => {
    const rect = element.getBoundingClientRect();
    return { tag: element.tagName.toLowerCase(), on_screen: onScreen(element), rect: [rect.left, rect.top, rect.width, rect.height].map(Math.round), text: (element.value ?? element.textContent ?? '').slice(0, 80), label: element.getAttribute('aria-label'), disabled: element.disabled };
  };
  const boxes = [...document.querySelectorAll('[data-e2e-message-input-box]')];
  const buttons = [...document.querySelectorAll('button[data-e2e-send-text-button]')];
  return JSON.stringify({
    box_count: boxes.length,
    button_count: buttons.length,
    window: [window.innerWidth, window.innerHeight],
    boxes_on_screen: boxes.filter(onScreen).map(describe),
    buttons_on_screen: buttons.filter(onScreen).map(describe),
  });
}

// realInput asks the service worker to type or click through
// Chrome's debugger, so the page sees real input.
async function realInput(request) {
  const answer = await sendToBackground({ kind: 'real-input', ...request });
  if (!answer || !answer.ok) throw new Error(`real input ${request.action}: ${answer ? answer.text : 'no answer'}`);
}

// clearUnsentReply empties the box when it holds exactly this reply, so a send
// that did not go leaves no draft behind. Anything else in it is left alone.
function clearUnsentReply(box, wanted) {
  if (box.textContent.trim() !== wanted) return;
  box.focus();
  document.execCommand('selectAll', false);
  document.execCommand('delete', false);
}

async function sendOutboxItem(item, items) {
  const finish = (outcome, messageID, error) => server(`/extension/outbox/${item.outbox_id}/result`, 'POST', { outcome, message_id: messageID || '', error: error || '' });
  const listItem = items.find((candidate) => candidate.conversationID === item.conversation_id);
  if (!listItem) return finish('failed', '', 'the conversation is not in the list on the page');
  if (!(await openConversation(listItem))) return finish('failed', '', 'the conversation did not open');
  // Anything new in the conversation goes to the server first, so the reply
  // is the only new outgoing message after Send.
  await sendUnknownMessages(listItem.conversationID, listItem.name);
  let box;
  try {
    box = messageBox();
  } catch (error) {
    return finish('failed', '', `${error.message}: ${sendControlsState()}`);
  }
  const wanted = item.body.trim();
  const draft = box.textContent.trim();
  // The same text already in the box is this reply, left by an earlier
  // attempt that did not send; anything else is the operator's own draft.
  if (draft !== '' && draft !== wanted) return finish('failed', '', 'the message box already held a draft, which the bridge left alone');
  const before = new Set(readOpenConversation().map((message) => message.message_id));
  const sentMessage = () => readOpenConversation().find((message) =>
    message.outgoing && !before.has(message.message_id) &&
    message.parts.some((part) => part.kind === 'text' && part.text === wanted));
  box.focus();
  try {
    if (draft === '') await realInput({ action: 'insert-text', text: item.body });
    if (!(await waitFor(() => box.textContent.trim() === wanted, 2000))) return finish('unconfirmed', '', `typed the text but the box holds "${box.textContent.trim().slice(0, 80)}": ${sendControlsState()}`);
    // A click on Send through the debugger sends; Enter through the debugger
    // left the text in the box (2026-10-26, outbox 7).
    const button = await waitFor(() => { try { const candidate = sendButton(); return candidate.disabled ? null : candidate; } catch (error) { return null; } }, 5000);
    if (!button) {
      const state = sendControlsState();
      clearUnsentReply(box, wanted);
      return finish('failed', '', `no single Send button on screen became enabled: ${state}`);
    }
    const rect = button.getBoundingClientRect();
    await realInput({ action: 'click', x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 });
    const pressed = `a click on "${button.getAttribute('aria-label')}"`;
    const sent = await waitFor(sentMessage, SEND_CONFIRM_TIMEOUT_MILLISECONDS);
    if (!sent) {
      clearUnsentReply(box, wanted);
      return finish('unconfirmed', '', `pressed ${pressed} but no new outgoing message with that text appeared; controls now ${sendControlsState()}`);
    }
    report('info', `outbox ${item.outbox_id}: sent by ${pressed}`);
    return finish('sent', sent.message_id, '');
  } catch (error) {
    return finish('unconfirmed', '', `${error.message}; controls now ${sendControlsState()}`);
  }
}

// --- The loop ---------------------------------------------------------------

async function tick() {
  if (busy || stopped) return;
  busy = true;
  try {
    await sendToBackground({ kind: 'tick' });
    const policy = await server('/extension/policy');
    // A pause means someone else is using this tab: touch nothing.
    if (Date.now() < policy.paused_until_ms) return;
    const items = conversationListItems();
    const namesSignature = JSON.stringify(items.map((item) => [item.conversationID, item.name]));
    if (namesSignature !== reportedNamesSignature) {
      await server('/extension/conversations', 'POST', { conversations: items.map((item) => ({ conversation_id: item.conversationID, name: item.name })) });
      reportedNamesSignature = namesSignature;
    }
    const readWhileUnread = new Set(policy.read_while_unread_conversation_ids);
    const { items: outbox } = await server('/extension/outbox');
    for (const outboxItem of outbox) {
      try {
        await sendOutboxItem(outboxItem, items);
      } catch (error) {
        report('error', `outbox ${outboxItem.outbox_id}: ${error.message}`);
      }
    }
    await readChangedConversations(conversationListItems(), readWhileUnread);
    await returnToConversationList();
  } catch (error) {
    if (!stopped) report('error', `tick: ${error.message}`);
  } finally {
    busy = false;
  }
}

report('info', `content script ${chrome.runtime.getManifest().version} started on ${location.pathname}`);
setInterval(tick, TICK_MILLISECONDS);
