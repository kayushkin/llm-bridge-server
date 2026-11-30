// Package bridgedatabases opens the SQLite files the mautrix bridges keep in
// their data folders, which multichat reads for facts Matrix does not carry
// (phone numbers, our own puppet ids, Discord's portals and message ids).
// The bridges own those files: multichat only reads them, but for the one
// table of mautrix-discord it writes (discordemoji). The files are opened
// with the pure-Go SQLite driver, since this server builds without C.
package bridgedatabases

import (
	"database/sql"
	"fmt"
	"net/url"

	_ "modernc.org/sqlite"
)

// OpenReadOnly opens the bridge database at path for reading only. Opening
// does not touch the file; the first query fails if it is missing.
func OpenReadOnly(path string) (*sql.DB, error) {
	database, err := sql.Open("sqlite", "file:"+escapedPath(path)+"?mode=ro")
	if err != nil {
		return nil, fmt.Errorf("open bridge database %s: %w", path, err)
	}
	return database, nil
}

// OpenReadWrite opens the bridge database at path for reading and writing,
// waiting up to five seconds for the bridge's own lock.
func OpenReadWrite(path string) (*sql.DB, error) {
	database, err := sql.Open("sqlite", "file:"+escapedPath(path)+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open bridge database %s: %w", path, err)
	}
	return database, nil
}

// escapedPath keeps a "?" or "#" in a file name from being read as the start
// of the URI's query or fragment.
func escapedPath(path string) string {
	return (&url.URL{Path: path}).EscapedPath()
}
