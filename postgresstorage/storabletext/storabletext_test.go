package storabletext

import (
	"database/sql"
	"testing"
)

func TestStorableReplacesWhatPostgresCannotHold(t *testing.T) {
	cases := []struct {
		name, text, want string
		changed          bool
	}{
		{"plain", "a note", "a note", false},
		{"NUL", "before\x00after", "before�after", true},
		{"two NULs", "\x00\x00", "��", true},
		{"bytes that are not UTF-8", "caf\xe9", "caf�", true},
		{"JSON NUL escape", `{"a":"x\u0000y"}`, `{"a":"x�y"}`, true},
		{"escaped backslash then u0000 is text", `{"a":"x\\u0000y"}`, `{"a":"x\\u0000y"}`, false},
		{"escaped backslash then a real escape", `["\\\u0000"]`, `["\\�"]`, true},
		{"u0000 in text that is not JSON stays", `see \u0000 here`, `see \u0000 here`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, changed := Storable(c.text)
			if got != c.want || changed != c.changed {
				t.Fatalf("Storable(%q) = %q, %v; want %q, %v", c.text, got, changed, c.want, c.changed)
			}
		})
	}
}

func TestArgumentsChangesOnlyText(t *testing.T) {
	before := RepairsMade()
	text := "a\x00b"
	blob := []byte("a\x00b")
	arguments := Arguments("items row 1", []any{"fine", "x\x00", &text, sql.NullString{String: "\x00", Valid: true}, blob, int64(7), nil})
	if arguments[0] != "fine" || arguments[1] != "x�" || *(arguments[2].(*string)) != "a�b" || arguments[3].(sql.NullString).String != "�" {
		t.Fatalf("text arguments: %#v", arguments)
	}
	if string(arguments[4].([]byte)) != "a\x00b" || arguments[5] != int64(7) || arguments[6] != nil {
		t.Fatalf("other arguments changed: %#v", arguments)
	}
	if text != "a\x00b" {
		t.Fatal("the caller's string was changed through its pointer")
	}
	if made := RepairsMade() - before; made != 3 {
		t.Fatalf("counted %d repairs, want 3", made)
	}
}
