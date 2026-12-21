# Work requests

People request work. Session agents can propose work to their operators.
A request can stand alone or point to
an issue (including a ticket), a project, a parent request or a session.
The request and its revisions live in the `work_requests` Postgres module.
Changing a request never starts a session, shares a transcript, changes a
ticket assignment or closes a ticket.

## Create and find work

Use the bridge's normal sign-in and CSRF protection. These are server paths;
the ticket UI prefixes them with `/api/bridge`. A signed-in person or the
internal service acting for one can call them. Peers, service principals
and the internal service acting alone cannot.

The only route open to a local session agent is `POST /work-requests`.
Use `LLM_BRIDGE_PRINCIPAL_TOKEN` as a bearer token and set `assignee_id`
to the session's human principal. The server rejects proposals through the
public proxy and from sessions started through a peer, even an administrator
peer. The usual issue and project checks apply. Omit `parent_request_id`
and `session_id`. The server links the proposing session itself. The first
action is `agent_proposed`. Every revision carries `proposed_by` with the
session ID, harness and agent ID (when set). The human remains the requester
for access and review. Linking a session by hand does not mark a proposal.

Proposals start as `requested`. Only the human assignee can accept or
decline. Acceptance does not start work. Even an administrator's agent
cannot read, accept, run, change or complete requests.

`POST /work-requests` returns the first revision (201):

```json
{
  "title": "Investigate the missing confirmation",
  "instructions": "Identify the cause and propose a test.",
  "request_type": "investigation",
  "assignee_id": "principal_000001"
}
```

Only `title`, `instructions` and the active person's `assignee_id` are
required. `request_type` is descriptive, not a permission or tool selection.
The server records the requester from the caller. Optional links:

- `issue_id`: the ticket's card ID or another issue ID. Linking or reassigning
  requires edit access. The assignee must have view access. The server checks
  current issue access on every read and write. Only administrators can
  access an issue that has no board.
- `project_id`: only an administrator may link a project, as for the projects API.
- `parent_request_id`: a request the caller can read, for example the
  investigation that led to a fix.
- `session_id`: a session on this server that the caller owns, or any session
  here for an administrator. The ID joins `session_ids` on the revision.

Links share IDs with participants, not access to the linked records.

`GET /work-requests` lists the latest revision of each visible request,
newest change first. Combine `assignee_id`, `status`, `issue_id`, `project_id`,
`parent_request_id` and `session_id` as query parameters. For an inbox, use
the signed-in person's ID from `GET /auth/principal` as `assignee_id`.

`GET /work-requests/{id}` returns one current revision. Only the requester,
current assignee and administrators can read it or its history. Other people
get 404. `GET /work-requests/{id}/history` returns all revisions oldest first,
including who made each change (`actor_id`), when (`recorded_at`), the action
and any note. After a handoff the new assignee sees the history; the previous
assignee loses access unless still the requester or an administrator.

## Change a request

`PATCH /work-requests/{id}` takes the `expected_revision` read by the caller
and one change. It returns the new revision (200). For example, the assignee
can accept, then submit a manual answer without starting an agent:

```json
{"expected_revision": 1, "status": "accepted"}
```

```json
{"expected_revision": 2, "status": "submitted", "response": "The mapping skips an empty reference."}
```

Only one update can use a revision. On 409 `revision_conflict`, read the
request again and review the change rather than retrying a stale decision.
Sending a status out of order gives 409 `invalid_transition`.

| Who | From | Allowed next status |
| --- | --- | --- |
| Assignee | `requested` | `accepted`, `declined` |
| Assignee | `accepted` | `in_progress`, `submitted`, `blocked`, `awaiting_information`, `failed` |
| Assignee | `in_progress` | `submitted`, `blocked`, `awaiting_information`, `failed` |
| Assignee | `blocked` or `awaiting_information` | The other waiting state, `in_progress`, `failed` |
| Assignee | `failed` | `in_progress` |
| Assignee | `changes_requested` | `in_progress`, `submitted`, `failed` |
| Requester or administrator | `submitted` | `completed`, `changes_requested` |
| Requester or administrator | Any except `completed` or `cancelled` | `cancelled` |

Only `submitted` accepts and requires `response`. Instead of a status change:

- Send `assignee_id` to hand off work. Either participant or an administrator
  may reassign, subject to issue access.
- Send `instructions` as requester or administrator to revise the task.
  Both reassignment and new instructions clear the current response and
  return the request to `requested`. History keeps the prior response.
- Send `session_id` to link another session, or `note` to record a comment.
  A note can also accompany any change. Only notes and session links can be
  added after completion or cancellation.

## Run an email review

Only the assigned administrator may start and poll a review. Accept the
request first. For an existing ticket, link its `issue_id` at creation.
Send `POST /work-requests/{id}/run-agent` with the current revision:

```json
{
  "expected_revision": 2,
  "options": {
    "agent_id": 1,
    "model_id": "<model-store id>",
    "board_id": "<board id>",
    "classify": true
  }
}
```

Use the numeric agent ID, not its slug. The agent supplies the role. The
model must route to a local Devin instance. The service checks dispatch
and agent grants and submits one `llm.completion` under the board's
organization and budget. Devin runs without tools. It sees the instructions,
ticket text and linked email text, not attachments. Held, capped, completed
or multi-board tickets and boards with active message triggers are refused.

To open a ticket instead, start with a self-assigned request without an
`issue_id`. Include `intake_id` and `column_id` in `options` and set
`classify` to true. Intake must be on and the message pending with
`no_thread_match`. The service takes the requester, subject and body from
mail, not from Devin. Do not run another importer on the same pending mail.

While the response says `in_progress` and `action` is `agent_started`,
poll the same POST with **only** `expected_revision` from that response.
It checks the saved operation, not a new call. A pending poll writes
nothing. A changed request returns 409; read it again before acting.
Cancel the request to prevent a pending result from being applied. This
does not cancel an operation already in the queue.

On success the service adds an internal summary with a next action and
submits the work for human review. `classify` also records a decision
against the board's active axes. It does not accept labels or complete
the request. The submitted revision's `note` contains the ticket, note
and optional decision IDs. No timer or inbox scan starts a review.

Mail, issues and work requests commit separately. If a write fails,
inspect the ticket, intake row and history before intervening. An
`agent_opening` revision reserves the intake ID even after failure:
finish a partial creation manually rather than opening another ticket.
If the server stops during `agent_starting`, `agent_opening` or
`agent_applying`, the assignee may mark it `failed` after one minute.
