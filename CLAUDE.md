# About gmessages-web-bridge

## What it owns

The operator's SMS, MMS and RCS texts, read from **Google Messages for web in Chrome on the MacBook** and carried into Matrix, so multichat and dash show them like any other platform (multichat platform `gmessagesweb`). It exists because copying messages.google.com cookies into mautrix-gmessages kept getting logged out by Google (12, 17 and 40 minutes, 2026-10-01; todo 602bbe76-21c3-4570-8509-6633e862e8f0). A signed-in Chrome tab keeps its cookies in the browser, so nothing is copied for Google to revoke. **mautrix-gmessages is untouched and stays unpaired**; its `@gmessages_…` rooms are the old ones.

Two halves: a **Chrome extension** (`extension/`, Manifest V3, loaded unpacked in the Mac's Chrome Default profile) that reads the page and types replies into it, and a **Go service** on this server that is a Matrix appservice registered with Synapse.

## Where this prompt lives

These sections are stored in agent-store as this repo's project prompt collection and rendered, with identical text, to `AGENTS.md` and `CLAUDE.md` at the repo root. Edit them on dash `/files`, or edit either rendered file: the 15-minute scan carries the edit back.

# How it works

## The extension reads only what the page shows

Every 5 seconds `content.js` (1) reports the conversation list's ids and names, (2) takes queued replies from the outbox and types each one, (3) opens up to three conversations whose list entry changed and sends the server every message it has not seen (`POST /extension/messages/unknown` first, so images are fetched only for new ones), and (4) goes back to the list. On a fresh page load every conversation counts as changed, so the first few minutes open each one in turn; a conversation that will not open (the "Google" verification-code chat did not, 2026-10-20) is skipped until its list entry changes.

The page keeps no readable copy of messages in IndexedDB (measured 2026-10-20: only caches), so the extension reads the DOM, by the page's own `data-e2e-*` attributes and `mws-*` element names: `a[data-e2e-conversation]` with the id in its `href` (`/web/conversations/<id>`), `mws-message-wrapper[msg-id][is-outgoing]`, and each part's `aria-label` ("Kat said: … Received on October 18, 2026 at 3:55 PM") for the sender label and the time, which is in the Mac's time zone and only to the minute. A message whose label has no date yet (still sending) is skipped until it has one. **When Google changes the page, these selectors are what break**; the extension then logs errors to the service's journal through `POST /extension/log`.

**Read receipts.** Opening a conversation in Messages for web can mark it read and send a read receipt. So the extension skips any conversation the list shows as unread (`data-e2e-is-unread`), unless the server allows it for that conversation (`read_while_unread`, set with `PUT /conversations/{id}/read-while-unread`, served to the extension by `GET /extension/policy`). It goes back to the list after every pass, so no conversation stays open while messages arrive. `page_visibility.js` runs in the page's own world before its code and tells it the tab is always hidden and unfocused, on the bet that the page marks read only what it believes someone sees. Whether that holds was being tested on DeAndre's conversation on 2026-10-20. Replying from Matrix opens the conversation, which reads it, as replying on the phone would.

## Rooms, puppets and ids

One Matrix room per Messages for web conversation, made by `@gmessageswebbot` on the conversation's first message, with `@admin` invited (multichat's sync worker accepts a bridge bot's invite) and an `m.bridge` state event. **A one-to-one conversation's `m.bridge` carries `com.beeper.room_type: "dm"`**, as the mautrix bridges mark theirs, so multichat names the room's one other person as its direct-message partner; the web bridge cannot tell from who has spoken, since a group where one person spoke has one puppet too. It reads it from the conversation id (`conversation_token.go`): base64url protobuf whose field 2 is Google's conversation id (the one mautrix-gmessages puts after `1.`) and whose field 1 is present only in a one-to-one conversation (all 18 one-to-one and 25 group conversations both bridges carried agreed, 2026-10-30). Every start rewrites the `m.bridge` of every room, so a room made before a field was added gets it; an id that is not such a token (the self-test's) is logged and left unmarked. The page names a sender only by its label, so a puppet is keyed by **conversation id plus sender label** (`PuppetLocalpart`, a hash, since Matrix localparts allow no capitals): the same name in two conversations is two puppets, and two people with the same name in one group are one. A message whose label names no one ("Received on October 24, 2026 at 9:07 PM.", seen on 2026-10-22 to 25) goes, in a one-to-one conversation, to the puppet named by the conversation's name, since that is the label the page gives the other person (42 of 42 one-to-one conversations, 2026-11-01); in a group it posts as `UnknownSenderLabel`. The operator's own messages sent from the phone are `@gmessagesweb_self`, which multichat lists in `SelfUserIDs`. Messages are sent with the page's time as `ts`. Images are uploaded to Synapse's media store; any other part (audio, video, files) becomes an `m.notice` naming what it was, so nothing vanishes without a trace.

`gmessages-web-bridge.db` maps conversation ids to rooms and the page's `msg-id`s to event ids; losing it gives every conversation a second room.

## Sending a reply

An `m.text` from `@admin` in a portal room reaches the appservice (`PUT /_matrix/app/v1/transactions/{id}`) and is queued in `outbox`. The extension claims it (`GET /extension/outbox`), opens the conversation, picks the one message box on screen (the page keeps a box for many conversations in the DOM: 185 on 2026-10-26, so only the box on top at its own centre counts), refuses if it already holds a draft, and types the text and clicks Send **through Chrome's debugger** (`chrome.debugger`, `Input.insertText` and `Input.dispatchMouseEvent`, in `background.js`). The page ignores input a script makes (2026-10-20: a script's click on Send and its Enter key both did nothing), and debugger input reaches it as real input. Chrome shows a "started debugging this browser" bar for the second it is attached. Enter sent through the debugger did not send (2026-10-26); the click does. Then it waits up to 30 seconds for a new outgoing message with that text. It reports `sent` with the page's `msg-id` (recorded as the operator's own event, so it is not posted back), `failed`, or `unconfirmed`. **A claimed item is never handed out again**, since typing it twice sends the text twice: a claim with no answer after 10 minutes becomes `unconfirmed`, and failed and unconfirmed ones post a notice in the room. Non-text messages from Matrix get a notice and are not sent.

**Sending one text with a person watching.** `scripts/send-one-text-with-computer-use.sh` is the slow way that does not depend on the extension's send: it pauses the extension (`PUT /extension/pause`, at most 15 minutes, held in memory only, so a restart ends it), has a computer-use agent on the Mac open the conversation, paste the text and click Send with the Mac's real mouse, and resumes the extension when it exits. The operator runs it from a dash button with the text in a box.

# Access and operations

## Unit, secrets and the Synapse registration

User unit `gmessages-web-bridge.service`, binary `~/bin/gmessages-web-bridge`, settings declared in `settings.go` (`GET /settings` on the extension address). Two listeners: the **extension API on `127.0.0.1:8326`**, and the **appservice on `172.20.0.1:8327`**, the gateway of Docker network `multichat_matrix_net`, so Synapse's container can reach it and the internet cannot. The three tokens (as, hs, extension) live in the host-local drop-in `~/.config/systemd/user/gmessages-web-bridge.service.d/secrets.conf` (mode 600), written once by `scripts/make-secrets.sh`. `scripts/install-synapse-registration.sh` writes `/data/gmessagesweb-registration.yaml` into Synapse's volume from them and lists it in `~/multichat/synapse/homeserver.yaml`; Synapse loads it only at restart (`cd ~/multichat && docker compose restart synapse`, which drops every bridge for about half a minute).

## The extension on the Mac

The Mac reaches this server only through the internet, as `https://dash.kayushkin.com/gmessages-web-bridge/`, which the dash vhost forwards to `127.0.0.1:8326` (the location block is in dash's nginx file). Every route but `/health` needs the extension token. The files live in `~/gmweb/extension` on the Mac: `GET /extension/package.tar.gz` serves the embedded `extension/` directory plus a `config.json` naming the server, and `token.txt` holds the token, written on the Mac and never in the package. **To update it**: on the Mac, fetch the package and untar it over `~/gmweb/extension` (token.txt stays). The service worker compares the manifest on disk with the running one on each tick and reloads itself, then reloads the Messages tab; bump `version` in `manifest.json` with every change or nothing reloads.

The Mac must be on, Chrome open, and a messages.google.com tab open and paired. If the Mac is off (it was, 2026-10-19 23:16Z to 2026-10-20 19:20Z) nothing bridges, and texts that arrive meanwhile come through once the page shows them. Chrome's "Allow JavaScript from Apple Events" would not switch on and its AppleScript window queries hang, so to inspect the page run JavaScript in DevTools and save the result with `copy()` and `LANG=en_US.UTF-8 pbpaste`.

# Working in this repo

## Build, test and deploy

`go test ./...` covers the bridge against a fake Matrix (`bridge_test.go`): one room per conversation, each message once, the operator's reply not posted back, a claim handed out once. `node --check` is all the extension gets; check a change on the real page. `./deploy.sh` from the main clone runs deploy-gate, the tests, the build and a `/health` check, and refuses without the secrets drop-in.
