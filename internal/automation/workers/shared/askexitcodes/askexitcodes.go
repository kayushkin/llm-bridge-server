// Package askexitcodes names the exit statuses of the ask program that a
// program running it acts on. Any failure not named here exits 1, and a bad
// flag exits 2, as the flag package does.
package askexitcodes

// SessionCannotBeContinued is ask's exit status when the session -session
// names will take no further turn: the bridge has no such session for the
// caller (404), or the session is over its spend ceiling (402). The same send
// would be refused on every retry, so a caller that must deliver its message
// opens a new session instead.
const SessionCannotBeContinued = 3
