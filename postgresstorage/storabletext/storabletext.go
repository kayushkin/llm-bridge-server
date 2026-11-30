// Package storabletext makes text read from a standalone store's SQLite file
// storable in Postgres, for the import commands.
//
// SQLite keeps any bytes in a TEXT value. Postgres text holds neither the
// character U+0000 nor bytes that are not UTF-8, and jsonb also refuses the
// JSON escape \u0000. One such value in a file would make its whole import
// fail, so every importer that reads free text passes it through here: each
// U+0000, each \u0000 escape in a JSON value, and each byte that is not part
// of a UTF-8 sequence becomes U+FFFD, the character every JSON answer of the old
// stores already showed for a broken sequence. Each value changed is logged
// with where it was, and counted; the import command prints the count at the
// end. The SQLite backup the landing keeps holds the original bytes.
package storabletext

import (
	"database/sql"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"
)

// ReplacementCharacter is what each unstorable character becomes.
const ReplacementCharacter = "�"

// nulEscape and replacementEscape are U+0000 and U+FFFD as JSON escapes.
const (
	nulEscape         = `\u0000`
	replacementEscape = `�`
)

// repairsMade counts the values changed by this process.
var repairsMade atomic.Int64

// RepairsMade is how many values this process has changed so far.
func RepairsMade() int64 {
	return repairsMade.Load()
}

// Storable returns text with every U+0000 and every byte that is not part of
// a UTF-8 sequence replaced by U+FFFD, and, when text is a JSON value, every \u0000
// escape replaced by �. changed says whether anything was replaced.
func Storable(text string) (storable string, changed bool) {
	storable, _ = TextColumnCanHold(text)
	if strings.Contains(storable, nulEscape) && json.Valid([]byte(storable)) {
		storable = replaceNulEscapes(storable)
	}
	return storable, storable != text
}

// TextColumnCanHold is text as a Postgres text column holds it: each byte that
// is not part of a UTF-8 sequence, and each U+0000, becomes one U+FFFD, which
// is what encoding/json writes for such a byte, so the JSON a store serves
// does not change. A JSON escape is text here and stays as it is. changed
// says whether anything was replaced.
func TextColumnCanHold(text string) (held string, changed bool) {
	if utf8.ValidString(text) && !strings.ContainsRune(text, 0) {
		return text, false
	}
	var storable strings.Builder
	storable.Grow(len(text) + 8)
	for index := 0; index < len(text); {
		character, size := utf8.DecodeRuneInString(text[index:])
		if (character == utf8.RuneError && size == 1) || character == 0 {
			storable.WriteString(ReplacementCharacter)
		} else {
			storable.WriteString(text[index : index+size])
		}
		index += size
	}
	return storable.String(), true
}

// replaceNulEscapes replaces each \u0000 escape of a JSON text with �.
// An escaped backslash followed by u0000 is text, not an escape, so the scan
// steps over every escape pair whole.
func replaceNulEscapes(jsonText string) string {
	var out strings.Builder
	out.Grow(len(jsonText))
	for index := 0; index < len(jsonText); index++ {
		if jsonText[index] != '\\' || index+1 >= len(jsonText) {
			out.WriteByte(jsonText[index])
			continue
		}
		if strings.HasPrefix(jsonText[index:], nulEscape) {
			out.WriteString(replacementEscape)
			index += len(nulEscape) - 1
			continue
		}
		out.WriteString(jsonText[index : index+2])
		index++
	}
	return out.String()
}

// Text is Storable for one value read from a file, logging and counting a
// change as at where (a table, a row's key and a column).
func Text(where, text string) string {
	storable, changed := Storable(text)
	if changed {
		Record(where)
	}
	return storable
}

// PlainText is TextColumnCanHold for one value read from a file, logging and
// counting a change as at where. It is for a column that keeps JSON as it was
// written (a json column, which takes the \u0000 escape, or plain text), so a
// JSON escape is left as it is.
func PlainText(where, text string) string {
	held, changed := TextColumnCanHold(text)
	if changed {
		Record(where)
	}
	return held
}

// Arguments replaces, in place, each text argument of one insert by its
// storable form, logging and counting each change as at where and the
// argument's position. Text arguments are string, *string and
// sql.NullString; bytes and every other type pass unchanged, since a []byte
// goes to a bytea column, which holds any bytes.
func Arguments(where string, arguments []any) []any {
	for index, argument := range arguments {
		switch typed := argument.(type) {
		case string:
			if storable, changed := Storable(typed); changed {
				arguments[index] = storable
				recordArgument(where, index)
			}
		case *string:
			if typed == nil {
				continue
			}
			if storable, changed := Storable(*typed); changed {
				arguments[index] = &storable
				recordArgument(where, index)
			}
		case sql.NullString:
			if !typed.Valid {
				continue
			}
			if storable, changed := Storable(typed.String); changed {
				arguments[index] = sql.NullString{String: storable, Valid: true}
				recordArgument(where, index)
			}
		}
	}
	return arguments
}

func recordArgument(where string, index int) {
	Record(where + ", value " + strconv.Itoa(index+1))
}

// Record logs and counts one value an importer changed as at where, for an
// importer that makes text storable itself.
func Record(where string) {
	repairsMade.Add(1)
	log.Printf("storable text: %s held U+0000 or bytes that are not UTF-8; each became U+FFFD", where)
}
