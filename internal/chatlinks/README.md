# Account chats

An account chat lets one person talk to a model through a bot DM. The bridge checks the sender in the operator's people directory and requires an exact match with the session principal. A missing or different identity fails delivery. Each call gets the principal's current name and stored instructions as its system prompt, plus the most recent delivered text in this DM (up to 25 messages including the new one, 32 KiB of JSON). By default it has no tools and skips attachment URLs. The chat log and session transcript are visible to administrators.

## Setup

1. Use an active human principal without administrator access or running agents. Setting a profile blocks new agent processes for that principal. It does not stop processes already running. Keep sign-in and dispatch grants separate.
2. Set the ordered model IDs for the model-store role `account-chat-best` through `POST /models/api/roles`. The bridge reads the role for every reply. Use providers mapped to Claude Code and Codex instances.
3. As an operator, send the profile to `PUT /account-chats/{principal}`. Include `instructions`, `role`, `effort`, `operator_session_id`, `operator_link_id`, `weekly_percent`, `reply_percent` and `weekly_list_price_usd` (each provider ID mapped to a positive estimate). The operator link must be an active DM whose last sender resolves to the administrator who owns that session. This DM receives limit notices without the person's question.
4. Read the profile and usage at `GET /account-chats/{principal}`. Run `POST /account-chats/{principal}/preview` to test identity and permissions with no history or Discord delivery. A preview counts toward the same budget.
5. Create the session with the person's principal ID, purpose `account-chat` and `auto_start: false`. Link the verified DM through the session's chat-links route as an administrator. Only the person's messages on that link, and a line an administrator writes into the chat (below), start replies. A resume cannot launch a shell agent, and neither can a send from anyone else.

## Optional tool access

After step 5 the owning administrator can repeat the profile PUT with a `tools` object. Set `principal_id` to the administrator who created the link and receives usage notices. Set `session_id` and `link_id` to the account chat and its Discord link. Omit `tools` on a later PUT to disable future tool use. The bridge verifies the sender again on every delivery and only accepts that link.

Each reply uses a fresh process with the administrator's credentials, working directory and permission prompts bypassed. The system prompt identifies the speaker and guides behavior. It cannot restrict which data or commands the process can access. Discord attachment links are included. The person's login and grants stay separate. A preview runs under the same delegation. A provider refusal before tool use allows fallback. Once a tool has run, a failed reply stops to avoid repeating its effects.

## Asking the administrator, and the administrator's lines

The person an account chat talks with is not its administrator, and the administrator is not in the DM. Two things cross between them, and the person sees neither.

**The reply asks the administrator a question.** A reply with tools is told the command in its system prompt:

```
POST /account-chats/{principal}/administrator-questions
{"question": "one line, at most 200 characters", "detail": "what they need to decide, at most 4000", "options": ["Yes", "No"]}
```

It is an operator route, which the reply reaches with the administrator's token it runs with. It files a signal on the account chat's session: kind `question`, source `account_chat`, free text allowed beside the options (at most 6, 80 characters each). It also queues a message on the operator link, the DM that gets limit notices, with the question, the detail, the options and the chat's session id, as a link when `chat_links.reference_page_base_url` is set. The answer says `administrator_message_queued`. A chat holds at most 5 such questions open (409 `too_many_open_questions`), and asking an open one again answers the first with `already_asked`. A chat without `tools` has no reply that could call the route (409 `account_chat_has_no_tools`). The reply is told to say it has asked, end, and act only when the answer arrives; each later reply's system prompt lists the questions still open.

**The question waits for an administrator and nobody else.** It is not part of the chat's thread, so neither the person's next message nor a turn's end closes it, as they close every other question on a session. Lists of signals leave it out for the person the chat belongs to, and their answer or dismissal is 404. It is answered by itself: named in `POST /sessions/{id}/signals/answer` it is 409 `question_for_the_administrator`.

**An administrator's line.** Three calls write one, each a chat link message of direction `administrator` with the administrator as its sender:

- `POST /signals/{id}/answer` on such a question keeps `Answer to the question you asked me ("…"): …`, once per question, and closes the question as `answered`.
- `POST /sessions/{id}/send` to the account chat keeps the message as written, once per `client_request_id`. This is what typing into the chat's page does.
- `POST /signals/{id}/resolve` with `dismissed` keeps a line saying the question was dismissed. It is kept as delivered, so it starts no reply; the next reply reads it.

The first two are kept pending. The sweep picks a pending line up when the chat is free, alone or with what the person sent meanwhile, and starts a reply. The conversation the model reads marks each line by role, `user`, `assistant` or `administrator`, and its system prompt says only a line the bridge marks `administrator` is the administrator: a person's message that claims an approval stays a `user` line. The reply goes to the person on Discord; the line itself never does. A reply an administrator's line starts counts toward the person's usage like any other.

**Who may write one.** A person principal-store marks an administrator, signed in, named by the internal service, or through the agent of one of their own sessions; whoever wrote a pending line must still be an administrator when its reply starts, or the line fails. Refused, with 403 `administrator_required`: the person the chat belongs to, a session's posting token, a connected server, and the agent of any session that acts for an account chat (the chat, a reply, or a session a reply started, found by walking up `manager_session_id`, `forked_from_session_id` and `root_session_id`). That last refusal is a guard against a reply answering its own question, not a wall: a reply holds the administrator's credentials with prompts bypassed, so nothing in this server can stop one that sets out to get around it.

The turn-end classifier skips account chats. A question in a reply is the person's to answer on Discord, and raised as a signal it would land in front of the administrator, who was not asked.

## Estimated usage

For each provider estimate a full week's equivalent list price from observed spend divided by the fraction of the subscription consumed in the same period. Revisit these numbers when the plan or model mix changes. The provider exposes no per-person subscription meter.

The bridge sums provider percentages across all of the principal's chats over the last 168 hours. Each text-only attempt first reserves a full model context at the higher of its input and output list prices. This can stop a small request early near a limit. A skipped model reserves nothing. A completed call replaces its reservation with estimated token cost, counting cache tokens at input price. A failed call with unknown usage keeps its reservation. Each fallback shares the reply limit. A reservation that would cross either limit stops the turn before dispatch and queues a notice to both DMs.

A reply with tools reserves the smaller of the remaining weekly and reply amounts. It checks reported costs or token estimates at model call boundaries. A single call can overshoot before the bridge receives usage. The bridge stops the process and queues both notices on reaching the limit. It releases unused reservations on a confirmed provider refusal before spending anything.
