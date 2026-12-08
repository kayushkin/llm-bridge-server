# @kayushkin/support-learning-types

TypeScript types for the support learning store's wire format, generated from
the Go types in `model` with [tygo](https://github.com/gzuidhof/tygo). The Go
package is the source of truth; do not edit `model.ts` by hand. Regenerate
with `./generate-ts.sh` in the store's folder.

A review action and a ticket lifecycle state are issues' types, so they come
from `@kayushkin/kanban-store-types` (issues' `ts/`) instead of being copied.

Source-only for now: install with `file:` and the path to this folder.
