// Runs in every Google Messages for web tab. The service worker picks one tab
// that shows the conversation list and sends it a tick every few seconds; that
// tab sends the operator's queued replies, then reads every conversation whose
// entry in the list changed and sends the server the messages it has not seen.
// A change to the list also starts a read at once, without waiting for a tick.
//
// It opens a conversation as soon as it changes, unread or not: reading it in
// Messages for web marks it read, and the operator chose that over waiting
// until they read it on the phone (2026-11-07).
//
// Chrome slows timers in a tab nobody is looking at, to one wake-up a minute
// after five minutes, so nothing here polls with a timer: ticks come from the
// service worker, and waits end on a change to the page.
//
// A picture stays on the page when the server says the conversation's pictures
// are not saved: its message goes up without the bytes, and only once the
// operator approves that one picture does a tick ask for them.
//
// It reads only what the page shows. The selectors are the page's own
// data-e2e-* test attributes and mws-* element names, measured on 2026-10-20;
// when Google changes the page, these are what break.

// After a conversation shows its messages, the page is taken as done drawing
// once it has gone this long without a change.
const QUIET_MILLISECONDS = 400;
const OPEN_TIMEOUT_MILLISECONDS = 15000;
const SEND_CONFIRM_TIMEOUT_MILLISECONDS = 30000;
const CONVERSATIONS_READ_PER_TICK = 3;
// A conversation that opens but shows no dated messages is tried on this many
// passes before it is left alone until its list entry changes.
const EMPTY_READ_ATTEMPTS = 3;
// How many times one read may ask the page for older messages, about 25 at a
// time, to reach the last one the server has or a picture it wants.
const OLDER_LOADS_PER_READ = 200;
// A load of older messages can stall (2026-12-26: one gave nothing in 15
// seconds, and the same scroll worked a minute later), so it is asked for this
// many times before the page is taken to have no older ones.
const ATTEMPTS_PER_OLDER_LOAD = 3;
// A conversation whose missed messages cannot be reached is tried on this many
// passes before what the page does show is posted with a gap before it.
const CATCH_UP_ATTEMPTS = 3;

const readSignatureByConversation = new Map();
const emptyReadAttemptsByConversation = new Map();
const catchUpAttemptsByConversation = new Map();
// The page lists only its newest conversations, about 29. After a long absence
// ones further down hold missed messages too, so the list is made longer for as
// long as the conversations it last showed had something new.
let listReachesBackFarEnough = false;
let postedSinceListGrew = 0;
let reportedNamesSignature = '';
let busy = false;
let passWanted = null;
let pausedUntil = 0;
let stopped = false;
let chosen = false;


// waitFor resolves with condition()'s first truthy value, checked now and on
// every change to the page, or with null once the time is up. It never polls:
// a polling loop in a hidden tab wakes once a minute, so a 15-second wait made
// of 200 ms sleeps checked once and gave up (2026-11-06: "could not open").
function waitFor(condition, timeoutMilliseconds) {
  const first = condition();
  if (first) return Promise.resolve(first);
  return new Promise((resolve) => {
    const observer = new MutationObserver(() => {
      const value = condition();
      if (!value) return;
      finish(value);
    });
    const timer = setTimeout(() => finish(null), timeoutMilliseconds);
    function finish(value) {
      observer.disconnect();
      clearTimeout(timer);
      resolve(value);
    }
    observer.observe(document.documentElement, { childList: true, subtree: true, attributes: true, characterData: true });
  });
}

// waitForQuiet resolves once the element has gone QUIET_MILLISECONDS without a
// change, or after timeoutMilliseconds whatever happens.
function waitForQuiet(element, timeoutMilliseconds) {
  return new Promise((resolve) => {
    let quietTimer = setTimeout(finish, QUIET_MILLISECONDS);
    const deadline = setTimeout(finish, timeoutMilliseconds);
    const observer = new MutationObserver(() => {
      clearTimeout(quietTimer);
      quietTimer = setTimeout(finish, QUIET_MILLISECONDS);
    });
    observer.observe(element, { childList: true, subtree: true, attributes: true, characterData: true });
    function finish() {
      observer.disconnect();
      clearTimeout(quietTimer);
      clearTimeout(deadline);
      resolve();
    }
  });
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

// listEntrySignature is what says a conversation changed: its name, the
// snippet of its newest message and whether it is unread. Not the entry's
// whole text, which holds a time like "14 min" that changes every minute and
// made the extension open every recent conversation once a minute.
function listEntrySignature(name, snippet, unread) {
  return JSON.stringify([name, snippet, unread]);
}

function conversationListItems() {
  return [...document.querySelectorAll('a[data-e2e-conversation]')].map((element) => {
    const name = (element.querySelector('[data-e2e-conversation-name]')?.textContent || '').trim();
    const snippet = (element.querySelector('[data-e2e-conversation-snippet]')?.textContent || '').trim();
    const unread = element.getAttribute('data-e2e-is-unread') === 'true';
    return {
      conversationID: conversationIDFromPath(element.getAttribute('href')),
      name,
      snippet,
      signature: listEntrySignature(name, snippet, unread),
      element,
    };
  }).filter((item) => item.conversationID && item.name);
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
        parts.push({ kind: 'image', source: part.querySelector('img')?.src || '', label });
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

// withImagesForServer turns a message's pictures into what the server is sent:
// their bytes, or, when the conversation's pictures are not saved, a mark that
// one was there. The page's own address for a picture never leaves it.
async function withImagesForServer(message, saveImages) {
  const parts = [];
  for (const part of message.parts) {
    if (part.kind !== 'image') { parts.push(part); continue; }
    if (!saveImages) { parts.push({ kind: 'withheld-image' }); continue; }
    if (!part.source) { parts.push({ kind: 'unsupported', description: `an image the page had not loaded (${part.label})` }); continue; }
    try {
      parts.push({ kind: 'image', ...(await imageAsBase64(part.source)) });
    } catch (error) {
      parts.push({ kind: 'unsupported', description: `an image the bridge could not read: ${error.message}` });
    }
  }
  return { ...message, parts };
}

// returnToConversationList goes back to the list only when the page hides it
// behind an open conversation (a narrow window); beside one, it stays open.
async function returnToConversationList() {
  if (!openConversationID() || document.querySelector('a[data-e2e-conversation]')) return;
  const listLink = document.querySelector('a[data-e2e-messages-title]');
  if (!listLink) throw new Error('no link back to the conversation list');
  listLink.click();
  if (!(await waitFor(() => !openConversationID(), OPEN_TIMEOUT_MILLISECONDS))) throw new Error('the conversation list did not come back');
}

async function openConversation(item) {
  if (openConversationID() === item.conversationID) return true;
  item.element.click();
  const opened = await waitFor(() => openConversationID() === item.conversationID && document.querySelector('[data-e2e-messages-list-content]'), OPEN_TIMEOUT_MILLISECONDS);
  return Boolean(opened);
}

function scrollingAncestorOf(element) {
  while (element) {
    const overflow = getComputedStyle(element).overflowY;
    if ((overflow === 'auto' || overflow === 'scroll') && element.scrollHeight > element.clientHeight) return element;
    element = element.parentElement;
  }
  return null;
}

// messagesScroller is the element that scrolls the open conversation.
function messagesScroller() {
  return scrollingAncestorOf(document.querySelector('[data-e2e-messages-list-content]'));
}

// listOlderConversations scrolls the conversation list to its end and waits for
// the page to list more. False means none came.
async function listOlderConversations() {
  const scroller = scrollingAncestorOf(document.querySelector('a[data-e2e-conversation]'));
  if (!scroller) return false;
  const listed = conversationListItems().length;
  scroller.scrollTop = scroller.scrollHeight;
  scroller.dispatchEvent(new Event('scroll'));
  return Boolean(await waitFor(() => conversationListItems().length > listed, OPEN_TIMEOUT_MILLISECONDS));
}

function scrollMessagesTo(end) {
  const scroller = messagesScroller();
  if (!scroller) return false;
  const reversed = getComputedStyle(scroller).flexDirection === 'column-reverse';
  if (end === 'oldest') scroller.scrollTop = reversed ? -scroller.scrollHeight : 0;
  else scroller.scrollTop = reversed ? 0 : scroller.scrollHeight;
  // A tab nobody looks at draws nothing, so Chrome sends it no scroll event.
  scroller.dispatchEvent(new Event('scroll'));
  return true;
}

function oldestShownMessageID() {
  return document.querySelector('mws-message-wrapper[msg-id]')?.getAttribute('msg-id') || '';
}

// loadOlderMessages scrolls to the oldest message shown and waits for the page
// to put older ones before it. False means none came.
async function loadOlderMessages() {
  const oldestBefore = oldestShownMessageID();
  for (let attempt = 0; attempt < ATTEMPTS_PER_OLDER_LOAD; attempt++) {
    // Already at the oldest message, a scroll there moves nothing and asks for
    // nothing, so a second attempt leaves it first.
    if (attempt > 0) {
      scrollMessagesTo('newest');
      await waitForQuiet(document.querySelector('[data-e2e-messages-list-content]'), OPEN_TIMEOUT_MILLISECONDS);
    }
    if (!scrollMessagesTo('oldest')) return false;
    if (await waitFor(() => oldestShownMessageID() !== oldestBefore, OPEN_TIMEOUT_MILLISECONDS)) {
      await waitForQuiet(document.querySelector('[data-e2e-messages-list-content]'), OPEN_TIMEOUT_MILLISECONDS);
      return true;
    }
  }
  return false;
}

// joinReadings puts a later reading of the open conversation together with
// what was read before, oldest first, whether or not the page still holds the
// newer messages once it has loaded older ones.
function joinReadings(kept, reading) {
  const keptIDs = new Set(kept.map((message) => message.message_id));
  const firstKept = reading.findIndex((message) => keptIDs.has(message.message_id));
  if (firstKept === -1) return [...reading, ...kept];
  return [...reading.slice(0, firstKept), ...kept, ...reading.slice(firstKept).filter((message) => !keptIDs.has(message.message_id))];
}

// CatchUpIncomplete says a conversation's missed messages were not all reached,
// so nothing of it may be posted yet: the newest ones alone would hide the gap.
class CatchUpIncomplete extends Error {}

// readSinceLastKnown reads the open conversation back to the newest message the
// server has. When it has some of the conversation but none of what the page
// shows, the ones between were missed while nothing was reading, so older ones
// are loaded until one it has appears.
async function readSinceLastKnown(conversationID, conversationName) {
  const ask = (messages) => server('/extension/messages/unknown', 'POST', { conversation_id: conversationID, message_ids: messages.map((message) => message.message_id) });
  let messages = readOpenConversation();
  let answer = await ask(messages);
  let loads = 0;
  const missedSome = () => messages.length > 0 && answer.conversation_has_messages && answer.unknown.length === messages.length;
  while (missedSome() && loads < OLDER_LOADS_PER_READ && await loadOlderMessages()) {
    loads++;
    messages = joinReadings(messages, readOpenConversation());
    answer = await ask(messages);
  }
  if (loads > 0) {
    scrollMessagesTo('newest');
    report('info', `${conversationID} (${conversationName}): loaded older messages ${loads} times to catch up`);
  }
  if (missedSome()) {
    const attempts = (catchUpAttemptsByConversation.get(conversationID) || 0) + 1;
    const what = `${conversationID} (${conversationName}): none of the ${messages.length} messages the page gave is one the server has`;
    if (attempts < CATCH_UP_ATTEMPTS) {
      catchUpAttemptsByConversation.set(conversationID, attempts);
      throw new CatchUpIncomplete(`${what}; posting none of them yet, trying again next pass (${attempts} of ${CATCH_UP_ATTEMPTS})`);
    }
    report('error', `${what} on ${CATCH_UP_ATTEMPTS} passes; posting them, and older ones than these were missed`);
  }
  catchUpAttemptsByConversation.delete(conversationID);
  // The oldest load can reach past where the server's record of the
  // conversation begins; posting those now would put them after newer ones.
  const known = new Set(messages.map((message) => message.message_id));
  for (const id of answer.unknown) known.delete(id);
  const oldestKnown = messages.findIndex((message) => known.has(message.message_id));
  if (loads > 0 && oldestKnown > 0) messages = messages.slice(oldestKnown);
  return { messages, answer };
}

// sendUnknownMessages posts the open conversation's messages the server has not
// seen. Messages with images go one at a time, since they are large.
async function sendUnknownMessages(conversationID, conversationName) {
  const { messages, answer } = await readSinceLastKnown(conversationID, conversationName);
  if (messages.length === 0) return 0;
  const unknownIDs = new Set(answer.unknown);
  const fresh = messages.filter((message) => unknownIDs.has(message.message_id));
  let batch = [];
  const flush = async () => {
    if (batch.length === 0) return;
    await server('/extension/messages', 'POST', { conversation_id: conversationID, conversation_name: conversationName, messages: batch });
    batch = [];
  };
  for (const message of fresh) {
    const carriesImage = answer.save_images && message.parts.some((part) => part.kind === 'image');
    if (carriesImage) await flush();
    batch.push(await withImagesForServer(message, answer.save_images));
    if (carriesImage || batch.length >= 25) await flush();
  }
  await flush();
  return fresh.length;
}

// --- Reading an image the operator approved --------------------------------

async function saveApprovedImage(image, items) {
  const finish = (result) => server(`/extension/withheld-images/${image.withheld_image_id}/result`, 'POST', result);
  const failed = (error) => finish({ outcome: 'failed', error });
  const listItem = items.find((candidate) => candidate.conversationID === image.conversation_id);
  if (!listItem) return failed('the conversation is not in the list on the page');
  if (!(await openConversation(listItem))) return failed('the conversation did not open');
  if (!(await waitFor(() => readOpenConversation().length > 0, OPEN_TIMEOUT_MILLISECONDS))) return failed('the conversation showed no messages');
  // Anything new in it goes up first, as before a reply.
  await sendUnknownMessages(listItem.conversationID, listItem.name);
  const wrapper = () => document.querySelector(`mws-message-wrapper[msg-id="${CSS.escape(image.message_id)}"]`);
  for (let loads = 0; !wrapper() && loads < OLDER_LOADS_PER_READ; loads++) {
    if (!(await loadOlderMessages())) break;
  }
  if (!wrapper()) return failed('the page no longer shows the message');
  wrapper().scrollIntoView();
  const partOnPage = () => readOpenConversation().find((message) => message.message_id === image.message_id)?.parts[image.part_index];
  const part = await waitFor(() => (partOnPage()?.source ? partOnPage() : null), OPEN_TIMEOUT_MILLISECONDS);
  if (!part) return failed('the page did not load the picture');
  try {
    return await finish({ outcome: 'read', ...(await imageAsBase64(part.source)) });
  } finally {
    scrollMessagesTo('newest');
  }
}

// readChangedConversations answers whether it got through every changed
// conversation on the list; false means another pass goes on with the rest.
async function readChangedConversations(items) {
  let read = 0;
  let finished = true;
  for (const item of items) {
    if (read >= CONVERSATIONS_READ_PER_TICK) {
      // More changed than one pass reads: go on at once, not at the next tick.
      wantPass();
      return false;
    }
    if (readSignatureByConversation.get(item.conversationID) === item.signature) continue;
    read++;
    if (!(await openConversation(item))) {
      // Not tried again until its list entry changes, so one conversation
      // that will not open cannot take a slot on every pass.
      readSignatureByConversation.set(item.conversationID, item.signature);
      report('error', `could not open conversation ${item.conversationID} (${item.name}); skipping it until its list entry changes`);
      continue;
    }
    // A large conversation can take a while to draw its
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
    await waitForQuiet(document.querySelector('[data-e2e-messages-list-content]'), OPEN_TIMEOUT_MILLISECONDS);
    let posted;
    try {
      posted = await sendUnknownMessages(item.conversationID, item.name);
    } catch (error) {
      if (!(error instanceof CatchUpIncomplete)) throw error;
      report('error', error.message);
      finished = false;
      continue;
    }
    postedSinceListGrew += posted;
    // Reading it marked it read, which changes its entry once more; take the
    // entry as read now so that change opens nothing.
    readSignatureByConversation.set(item.conversationID, listEntrySignature(item.name, item.snippet, false));
    if (posted > 0) console.log('[gmessages bridge]', `${item.name}: sent ${posted} new messages`);
  }
  return finished;
}

// reachFurtherDownTheList makes the list longer once everything on it is read,
// and asks for a pass over what that showed.
async function reachFurtherDownTheList() {
  if (listReachesBackFarEnough || conversationListItems().length === 0) return;
  if (postedSinceListGrew > 0 && await listOlderConversations()) {
    postedSinceListGrew = 0;
    report('info', `listed older conversations to catch up; ${conversationListItems().length} are listed now`);
    wantPass();
    return;
  }
  listReachesBackFarEnough = true;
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
  try {
    await sendUnknownMessages(listItem.conversationID, listItem.name);
  } catch (error) {
    if (!(error instanceof CatchUpIncomplete)) throw error;
    // Sent now, the reply would read as the newest known message and hide the
    // ones still missing before it.
    return finish('failed', '', `not typed: messages missed earlier in this conversation are still being fetched, so send it again in a few minutes (${error.message})`);
  }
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

async function reportConversationNames() {
  const items = conversationListItems();
  const namesSignature = JSON.stringify(items.map((item) => [item.conversationID, item.name]));
  if (namesSignature === reportedNamesSignature) return;
  await server('/extension/conversations', 'POST', { conversations: items.map((item) => ({ conversation_id: item.conversationID, name: item.name })) });
  reportedNamesSignature = namesSignature;
}

// pass does one round of work. A tick from the service worker also asks the
// server for queued replies; a change to the list only reads.
async function pass(withOutbox) {
  // A change to the list can ask for a pass while a tick is still learning of
  // a pause.
  if (!withOutbox && Date.now() < pausedUntil) return;
  if (withOutbox) {
    const work = await server('/extension/work');
    // A pause means someone else is using this tab: touch nothing, and let no
    // change to the list start a read until it ends.
    pausedUntil = work.paused_until_ms;
    if (Date.now() < pausedUntil) return;
    const items = conversationListItems();
    for (const outboxItem of work.outbox) {
      try {
        await sendOutboxItem(outboxItem, items);
      } catch (error) {
        report('error', `outbox ${outboxItem.outbox_id}: ${error.message}`);
      }
    }
    for (const image of work.images_to_save) {
      try {
        await saveApprovedImage(image, items);
      } catch (error) {
        report('error', `withheld image ${image.withheld_image_id}: ${error.message}`);
      }
    }
  }
  await reportConversationNames();
  const finished = await readChangedConversations(conversationListItems());
  await returnToConversationList();
  if (finished) await reachFurtherDownTheList();
}

// wantPass runs a pass now, or right after the one running, never two at once.
function wantPass(withOutbox = false) {
  if (stopped || !chosen) return;
  passWanted = { withOutbox: Boolean(withOutbox || (passWanted && passWanted.withOutbox)) };
  if (busy) return;
  runPasses();
}

async function runPasses() {
  busy = true;
  try {
    while (passWanted && !stopped && chosen) {
      const { withOutbox } = passWanted;
      passWanted = null;
      try {
        await pass(withOutbox);
      } catch (error) {
        if (!stopped) report('error', `pass: ${error.message}`);
      }
    }
  } finally {
    busy = false;
  }
}

// A change to the conversation list starts a read at once, unless the last
// tick found the extension paused.
const listObserver = new MutationObserver(() => {
  if (Date.now() >= pausedUntil) wantPass(false);
});

// The service worker's port: it chooses this tab or not, and sends ticks to
// the chosen one. The port also tells it whether this tab shows the
// conversation list, so a tab showing Google's "Use Messages for web here?"
// prompt is never chosen.
let port = null;
let reportedReady = null;

function showsConversationList() {
  return Boolean(document.querySelector('a[data-e2e-conversation]'));
}

function tellReadiness() {
  const ready = showsConversationList();
  if (!port || ready === reportedReady) return;
  reportedReady = ready;
  port.postMessage({ kind: 'ready', ready });
}

function connect() {
  try {
    port = chrome.runtime.connect({ name: 'messages-tab' });
  } catch (error) {
    // "Extension context invalidated": the extension was reloaded under us.
    stopped = true;
    return;
  }
  reportedReady = null;
  port.onMessage.addListener((message) => {
    if (message.kind === 'chosen') {
      chosen = message.chosen;
      if (chosen) {
        listObserver.observe(document.documentElement, { childList: true, subtree: true, characterData: true, attributes: true, attributeFilter: ['data-e2e-is-unread'] });
        report('info', `this tab now bridges (content script ${chrome.runtime.getManifest().version})`);
        wantPass(true);
      } else {
        listObserver.disconnect();
      }
    } else if (message.kind === 'tick') {
      wantPass(true);
    }
  });
  port.onDisconnect.addListener(() => {
    chosen = false;
    listObserver.disconnect();
    port = null;
    // The service worker restarted or the extension was reloaded; a reload
    // also reloads this tab, so only a live context connects again.
    if (chrome.runtime?.id) setTimeout(connect, 1000);
    else stopped = true;
  });
  tellReadiness();
}

new MutationObserver(tellReadiness).observe(document.documentElement, { childList: true, subtree: true });
connect();
