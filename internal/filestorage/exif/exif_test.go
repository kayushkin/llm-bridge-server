package exif

import (
	"errors"
	"testing"
)

// A pointer entry of a type with no size has no bytes to point with.
func TestAPointerWithNoValueIsAnErrorAndNoCrash(t *testing.T) {
	segment := append([]byte("Exif\x00\x00"), "II\x2a\x00\x08\x00\x00\x00"+ // little-endian, first directory at 8
		"\x01\x00"+ // one entry:
		"\x69\x87\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00"+ // the EXIF pointer, of type 0
		"\x00\x00\x00\x00"...)
	file := append([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0, byte(len(segment) + 2)}, segment...)
	if facts, err := Read(file); !errors.Is(err, errShortExif) || facts.Orientation != 1 {
		t.Fatalf("facts = %+v, error %v; want errShortExif", facts, err)
	}
}
