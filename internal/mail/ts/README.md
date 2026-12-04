# @kayushkin/ticket-mail-types

TypeScript types for ticket mail's wire format, generated with
[tygo](https://github.com/gzuidhof/tygo) from two Go files of
`internal/mail/ticketmail` (`records.go`, the stored records and their
vocabularies, and `wire.go`, every request and answer) and from
`internal/mail/localmail/source_states.go`. The Go packages are the source of
truth; do not edit `ticket-mail.ts` or `source-states.ts` by hand. Regenerate
with `./generate-ts.sh` in `internal/mail`.

`../docs/TICKET-MAIL-CONTRACTS.md` says which route takes and answers which
type, who may call it, and what each state means. All paths sit behind the
bridge's `/mail/` prefix.

A field Go writes with `omitempty` is optional here and absent when empty. The
two fields that are always present and may be `null` say so:
`IntakeStatusResponse.position` and `IntakeMessageDetailResponse.identity`.
Every list is an array, never `null`.

Source-only for now: install with `file:<path to this folder>`.
