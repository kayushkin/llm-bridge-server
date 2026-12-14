# Work requests

One person asks another for work. A request can stand alone or point to
an issue (including a ticket), a project, a parent request or a session.
The request and its revisions live in the `work_requests` Postgres module.
Changing a request never starts a session, shares a transcript, changes a
ticket assignment or closes a ticket.

## Create and find work

Use the bridge's normal sign-in and CSRF protection. These are server paths;
the ticket UI prefixes them with `/api/bridge`. A signed-in person or the
internal service acting for one can call them. A peer, a session agent, a
service principal or the internal service acting alone cannot.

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
