# Account chats

An account chat lets one person talk to a model through a bot DM. The bridge checks the sender in the operator's people directory and requires an exact match with the session principal. A missing or different identity fails delivery. Each call gets the principal's current name and stored instructions as its system prompt, plus the most recent delivered text in this DM (up to 25 messages including the new one, 32 KiB of JSON). By default it has no tools and skips attachment URLs. The chat log and session transcript are visible to administrators.

## Setup

1. Use an active human principal without administrator access or running agents. Setting a profile blocks new agent processes for that principal. It does not stop processes already running. Keep sign-in and dispatch grants separate.
2. Set the ordered model IDs for the model-store role `account-chat-best` through `POST /models/api/roles`. The bridge reads the role for every reply. Use providers mapped to Claude Code and Codex instances.
3. As an operator, send the profile to `PUT /account-chats/{principal}`. Include `instructions`, `role`, `effort`, `operator_session_id`, `operator_link_id`, `weekly_percent`, `reply_percent` and `weekly_list_price_usd` (each provider ID mapped to a positive estimate). The operator link must be an active DM whose last sender resolves to the administrator who owns that session. This DM receives limit notices without the person's question.
4. Read the profile and usage at `GET /account-chats/{principal}`. Run `POST /account-chats/{principal}/preview` to test identity and permissions with no history or Discord delivery. A preview counts toward the same budget.
5. Create the session with the person's principal ID, purpose `account-chat` and `auto_start: false`. Link the verified DM through the session's chat-links route as an administrator. Only incoming messages on that link start replies. A direct send or resume cannot launch a shell agent.

## Optional tool access

After step 5 the owning administrator can repeat the profile PUT with a `tools` object. Set `principal_id` to the administrator who created the link and receives usage notices. Set `session_id` and `link_id` to the account chat and its Discord link. Omit `tools` on a later PUT to disable future tool use. The bridge verifies the sender again on every delivery and only accepts that link.

Each reply uses a fresh process with the administrator's credentials, working directory and permission prompts bypassed. The system prompt identifies the speaker and guides behavior. It cannot restrict which data or commands the process can access. Discord attachment links are included. The person's login and grants stay separate. A preview runs under the same delegation. A provider refusal before tool use allows fallback. Once a tool has run, a failed reply stops to avoid repeating its effects.

## Estimated usage

For each provider estimate a full week's equivalent list price from observed spend divided by the fraction of the subscription consumed in the same period. Revisit these numbers when the plan or model mix changes. The provider exposes no per-person subscription meter.

The bridge sums provider percentages across all of the principal's chats over the last 168 hours. Each text-only attempt first reserves a full model context at the higher of its input and output list prices. This can stop a small request early near a limit. A skipped model reserves nothing. A completed call replaces its reservation with estimated token cost, counting cache tokens at input price. A failed call with unknown usage keeps its reservation. Each fallback shares the reply limit. A reservation that would cross either limit stops the turn before dispatch and queues a notice to both DMs.

A reply with tools reserves the smaller of the remaining weekly and reply amounts. It checks reported costs or token estimates at model call boundaries. A single call can overshoot before the bridge receives usage. The bridge stops the process and queues both notices on reaching the limit. It releases unused reservations on a confirmed provider refusal before spending anything.
