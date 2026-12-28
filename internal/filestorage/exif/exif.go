// Package exif reads the few facts this server uses from a JPEG's EXIF block,
// and turns a picture the way that block says it stands.
package exif

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"strings"
	"time"
)

// Facts are what is read from a JPEG's EXIF block: when the camera took it,
// where, and which way up it is.
type Facts struct {
	TakenLocal  string // "2006:01:02 15:04:05" as the camera wrote it, no zone; "" when absent
	TakenOffset string // "+08:00" from OffsetTimeOriginal; "" when absent
	Orientation int    // 1 to 8; 1 when absent
	Latitude    *float64
	Longitude   *float64
}

// TakenAt turns the camera's time into an instant. Without an offset in the
// file, zone says where the camera was. ok is false when the file has no date.
func (facts Facts) TakenAt(zone *time.Location) (time.Time, bool, error) {
	if facts.TakenLocal == "" {
		return time.Time{}, false, nil
	}
	if facts.TakenOffset != "" {
		taken, err := time.Parse("2006:01:02 15:04:05-07:00", facts.TakenLocal+facts.TakenOffset)
		return taken, err == nil, err
	}
	if zone == nil {
		return time.Time{}, false, fmt.Errorf("the photo says %s with no time zone; give one", facts.TakenLocal)
	}
	taken, err := time.ParseInLocation("2006:01:02 15:04:05", facts.TakenLocal, zone)
	return taken, err == nil, err
}

// Read reads the EXIF facts of a JPEG. A file that is not a JPEG, or has
// no EXIF block, answers empty facts and no error.
func Read(file []byte) (Facts, error) {
	facts := Facts{Orientation: 1}
	if len(file) < 4 || file[0] != 0xFF || file[1] != 0xD8 {
		return facts, nil
	}
	position := 2
	for position+4 <= len(file) {
		if file[position] != 0xFF {
			return facts, nil
		}
		marker := file[position+1]
		if marker == 0xDA || marker == 0xD9 {
			return facts, nil
		}
		length := int(binary.BigEndian.Uint16(file[position+2:]))
		if length < 2 || position+2+length > len(file) {
			return facts, nil
		}
		segment := file[position+4 : position+2+length]
		if marker == 0xE1 && bytes.HasPrefix(segment, []byte("Exif\x00\x00")) {
			return parseTIFF(segment[6:], facts)
		}
		position += 2 + length
	}
	return facts, nil
}

var errShortExif = errors.New("the EXIF block is cut short")

// The EXIF tags read here. IFD0 holds the first three; the other two groups sit
// in the directories its two pointers name.
const (
	tagOrientation        = 0x0112
	tagExifDirectory      = 0x8769
	tagGPSDirectory       = 0x8825
	tagTakenLocal         = 0x9003
	tagTakenOffset        = 0x9011
	tagLatitudeReference  = 1
	tagLatitude           = 2
	tagLongitudeReference = 3
	tagLongitude          = 4
)

// tiffBlock is the TIFF file an EXIF block holds.
type tiffBlock struct {
	bytes []byte
	order binary.ByteOrder
}

// tiffValue is one entry's value: its bytes, wherever they sit.
type tiffValue struct {
	bytes []byte
	order binary.ByteOrder
}

type tiffEntry struct {
	tag   uint16
	value tiffValue
}

func parseTIFF(tiff []byte, facts Facts) (Facts, error) {
	if len(tiff) < 8 {
		return facts, errShortExif
	}
	block := tiffBlock{bytes: tiff}
	switch string(tiff[:2]) {
	case "II":
		block.order = binary.LittleEndian
	case "MM":
		block.order = binary.BigEndian
	default:
		return facts, errors.New("the EXIF block has no byte order")
	}
	first, err := block.directoryAt(tiffValue{tiff[4:8], block.order})
	if err != nil {
		return facts, err
	}
	for _, entry := range first {
		switch entry.tag {
		case tagOrientation:
			facts.readOrientation(entry.value)
		case tagExifDirectory:
			err = facts.readTaken(block, entry.value)
		case tagGPSDirectory:
			err = facts.readPlace(block, entry.value)
		}
		if err != nil {
			return facts, err
		}
	}
	if facts.TakenLocal == "0000:00:00 00:00:00" {
		facts.TakenLocal = ""
	}
	return facts, nil
}

// directoryAt reads the entries of the directory a pointer names. An entry
// whose value lies past the end of the block is left out.
func (block tiffBlock) directoryAt(pointer tiffValue) ([]tiffEntry, error) {
	if len(pointer.bytes) < 4 {
		return nil, errShortExif
	}
	offset := int(block.order.Uint32(pointer.bytes))
	if offset+2 > len(block.bytes) {
		return nil, errShortExif
	}
	count := int(block.order.Uint16(block.bytes[offset:]))
	entries := []tiffEntry{}
	for index := range count {
		start := offset + 2 + index*12
		if start+12 > len(block.bytes) {
			return nil, errShortExif
		}
		if value, ok := block.valueOf(block.bytes[start : start+12]); ok {
			entries = append(entries, tiffEntry{block.order.Uint16(block.bytes[start:]), value})
		}
	}
	return entries, nil
}

// valueOf finds the value of a twelve-byte entry: in its last four bytes when
// it fits there, else where they point. ok is false when that is past the end.
func (block tiffBlock) valueOf(entry []byte) (value tiffValue, ok bool) {
	bytesEach := map[uint16]int{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 7: 1, 9: 4, 10: 8}
	size := bytesEach[block.order.Uint16(entry[2:])] * int(block.order.Uint32(entry[4:]))
	if size <= 4 {
		return tiffValue{entry[8 : 8+size], block.order}, true
	}
	offset := int(block.order.Uint32(entry[8:]))
	if offset+size > len(block.bytes) {
		return tiffValue{}, false
	}
	return tiffValue{block.bytes[offset : offset+size], block.order}, true
}

func (value tiffValue) text() string { return strings.TrimRight(string(value.bytes), "\x00 ") }

// rationals reads a list of fractions; nil when one divides by zero.
func (value tiffValue) rationals() []float64 {
	numbers := []float64{}
	for start := 0; start+8 <= len(value.bytes); start += 8 {
		denominator := value.order.Uint32(value.bytes[start+4:])
		if denominator == 0 {
			return nil
		}
		numbers = append(numbers, float64(value.order.Uint32(value.bytes[start:]))/float64(denominator))
	}
	return numbers
}

func (facts *Facts) readOrientation(value tiffValue) {
	if len(value.bytes) < 2 {
		return
	}
	if orientation := int(value.order.Uint16(value.bytes)); orientation >= 1 && orientation <= 8 {
		facts.Orientation = orientation
	}
}

func (facts *Facts) readTaken(block tiffBlock, pointer tiffValue) error {
	entries, err := block.directoryAt(pointer)
	for _, entry := range entries {
		switch entry.tag {
		case tagTakenLocal:
			facts.TakenLocal = entry.value.text()
		case tagTakenOffset:
			facts.TakenOffset = entry.value.text()
		}
	}
	return err
}

// readPlace reads the camera's place. A camera with no fix writes zeros, which
// is no place.
func (facts *Facts) readPlace(block tiffBlock, pointer tiffValue) error {
	entries, err := block.directoryAt(pointer)
	if err != nil {
		return err
	}
	var latitudeReference, longitudeReference string
	var latitude, longitude []float64
	for _, entry := range entries {
		switch entry.tag {
		case tagLatitudeReference:
			latitudeReference = entry.value.text()
		case tagLatitude:
			latitude = entry.value.rationals()
		case tagLongitudeReference:
			longitudeReference = entry.value.text()
		case tagLongitude:
			longitude = entry.value.rationals()
		}
	}
	if len(latitude) != 3 || len(longitude) != 3 || (latitude[0] == 0 && longitude[0] == 0) {
		return nil
	}
	facts.Latitude = degrees(latitude, latitudeReference == "S")
	facts.Longitude = degrees(longitude, longitudeReference == "W")
	return nil
}

// degrees joins degrees, minutes and seconds, below zero for south and west.
func degrees(parts []float64, negative bool) *float64 {
	value := parts[0] + parts[1]/60 + parts[2]/3600
	if negative {
		value = -value
	}
	return &value
}

// Upright turns an image the way its EXIF orientation says, so it stands as
// the camera's owner saw it.
func Upright(source image.Image, orientation int) image.Image {
	if orientation <= 1 || orientation > 8 {
		return source
	}
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	swapped := orientation >= 5
	targetWidth, targetHeight := width, height
	if swapped {
		targetWidth, targetHeight = height, width
	}
	target := image.NewRGBA(image.Rect(0, 0, targetWidth, targetHeight))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			var targetX, targetY int
			switch orientation {
			case 2:
				targetX, targetY = width-1-x, y
			case 3:
				targetX, targetY = width-1-x, height-1-y
			case 4:
				targetX, targetY = x, height-1-y
			case 5:
				targetX, targetY = y, x
			case 6:
				targetX, targetY = height-1-y, x
			case 7:
				targetX, targetY = height-1-y, width-1-x
			case 8:
				targetX, targetY = y, width-1-x
			}
			target.Set(targetX, targetY, source.At(bounds.Min.X+x, bounds.Min.Y+y))
		}
	}
	return target
}
