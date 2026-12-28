// Package videosize reads how large a browser draws a video, from what the
// file says about its tracks: MP4 and QuickTime, WebM and Matroska. No frame is
// decoded, and only the few headers on the way to the size are read.
package videosize

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// ErrNoSize is a file that states no video size this package can read: another
// format, one with no video track, or one cut short.
var ErrNoSize = errors.New("no video size to read")

// maximumParts is how many boxes or elements are looked at before a file is
// given up on. A real one names its video track within a few dozen.
const maximumParts = 10_000

// Read answers the width and height of the first video track, changing places
// when the file says the camera was on its side.
func Read(file io.ReaderAt, fileSize int64) (width, height int, err error) {
	container := &container{file: file}
	start, err := container.bytesAt(0, 8)
	if err != nil {
		return 0, 0, err
	}
	switch {
	case string(start[:4]) == elementHeader:
		container.readHeader = container.elementHeaderAt
		return container.sizeOfWebM(fileSize)
	case string(start[4:]) == boxFileType || string(start[4:]) == boxMovie:
		container.readHeader = container.boxHeaderAt
		return container.sizeOfMP4(fileSize)
	}
	return 0, 0, fmt.Errorf("%w: neither MP4 nor WebM", ErrNoSize)
}

// container is a file made of parts that hold a kind, a length and either
// bytes or more parts. MP4 calls them boxes and WebM elements; readHeader is
// all that differs in walking them.
type container struct {
	file       io.ReaderAt
	readHeader func(at, end int64) (part, error)
	parts      int
}

// part is one box or element: what it is and where its content stands.
type part struct {
	kind       string
	start, end int64
}

func (c *container) bytesAt(at int64, count int) ([]byte, error) {
	content := make([]byte, count)
	if _, err := c.file.ReadAt(content, at); errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: the file ends too soon", ErrNoSize)
	} else if err != nil {
		return nil, err
	}
	return content, nil
}

// errFound ends a walk that has what it came for.
var errFound = errors.New("found")

// eachPartOf calls visit with every part between start and end, in order,
// until visit answers an error.
func (c *container) eachPartOf(start, end int64, visit func(part) error) error {
	for at := start; at < end; {
		if c.parts++; c.parts > maximumParts {
			return fmt.Errorf("%w: more than %d parts", ErrNoSize, maximumParts)
		}
		next, err := c.readHeader(at, end)
		if err != nil {
			return err
		}
		if next.end > end || next.start > next.end {
			return fmt.Errorf("%w: a part reaches past what holds it", ErrNoSize)
		}
		if err := visit(next); err != nil {
			return err
		}
		at = next.end
	}
	return nil
}

// size is a track's width and height as they are found.
type size struct{ width, height int }

// firstSize walks the parts between start and end and answers the first size
// that visit finds in one.
func (c *container) firstSize(start, end int64, visit func(part) (size, error)) (size, error) {
	var found size
	err := c.eachPartOf(start, end, func(next part) error {
		var err error
		if found, err = visit(next); err == nil && found.width > 0 && found.height > 0 {
			return errFound
		}
		return err
	})
	if errors.Is(err, errFound) {
		return found, nil
	}
	return size{}, err
}

func (found size) orNone() (width, height int, err error) {
	if found.width <= 0 || found.height <= 0 {
		return 0, 0, fmt.Errorf("%w: no video track", ErrNoSize)
	}
	return found.width, found.height, nil
}

// The boxes of an MP4 on the way to its size (ISO/IEC 14496-12).
const (
	boxFileType    = "ftyp"
	boxMovie       = "moov"
	boxTrack       = "trak"
	boxTrackHeader = "tkhd"
	boxMedia       = "mdia"
	boxHandler     = "hdlr"
	handlerVideo   = "vide"
)

// boxHeaderAt reads a box's 32-bit length, its kind and, where the length is
// 1, the 64-bit length after it. A length of 0 runs to the end.
func (c *container) boxHeaderAt(at, end int64) (part, error) {
	header, err := c.bytesAt(at, 8)
	if err != nil {
		return part{}, err
	}
	box := part{kind: string(header[4:]), start: at + 8}
	switch length := int64(binary.BigEndian.Uint32(header)); length {
	case 0:
		box.end = end
	case 1:
		long, err := c.bytesAt(at+8, 8)
		if err != nil {
			return part{}, err
		}
		box.start = at + 16
		// One past what an int64 holds turns negative, which no part may be.
		box.end = at + int64(binary.BigEndian.Uint64(long)) //nolint:gosec // checked by eachPartOf
	default:
		box.end = at + length
	}
	return box, nil
}

func (c *container) sizeOfMP4(fileSize int64) (width, height int, err error) {
	found, err := c.firstSize(0, fileSize, func(box part) (size, error) {
		if box.kind != boxMovie {
			return size{}, nil
		}
		return c.firstSize(box.start, box.end, func(track part) (size, error) {
			if track.kind != boxTrack {
				return size{}, nil
			}
			return c.sizeOfTrack(track)
		})
	})
	if err != nil {
		return 0, 0, err
	}
	return found.orNone()
}

// sizeOfTrack answers a video track's size, and none for a track of anything
// else, such as sound or a cover picture's timecodes.
func (c *container) sizeOfTrack(track part) (size, error) {
	var stated size
	isVideo := false
	err := c.eachPartOf(track.start, track.end, func(box part) error {
		var err error
		switch box.kind {
		case boxTrackHeader:
			stated, err = c.sizeInTrackHeader(box)
		case boxMedia:
			isVideo, err = c.isVideoMedia(box)
		}
		return err
	})
	if err != nil || !isVideo {
		return size{}, err
	}
	return stated, nil
}

// sizeInTrackHeader reads the size at the end of a track header and the matrix
// before it, which says how the picture is turned.
func (c *container) sizeInTrackHeader(box part) (size, error) {
	version, err := c.bytesAt(box.start, 1)
	if err != nil {
		return size{}, err
	}
	matrixAt := int64(40)
	if version[0] == 1 {
		matrixAt = 52 // its times and length take 64 bits each
	}
	const matrixBytes = 36
	content, err := c.bytesAt(box.start+matrixAt, matrixBytes+8)
	if err != nil {
		return size{}, err
	}
	number := func(position int) uint32 { return binary.BigEndian.Uint32(content[position*4:]) }
	stated := size{width: int(number(9) >> 16), height: int(number(10) >> 16)}
	// The matrix is a, b, u, c, d, v, x, y, w. A quarter turn has b and c alone.
	if number(0) == 0 && number(4) == 0 && number(1) != 0 && number(3) != 0 {
		stated.width, stated.height = stated.height, stated.width
	}
	return stated, nil
}

func (c *container) isVideoMedia(media part) (bool, error) {
	isVideo := false
	err := c.eachPartOf(media.start, media.end, func(box part) error {
		if box.kind != boxHandler {
			return nil
		}
		content, err := c.bytesAt(box.start, 12)
		if err != nil {
			return err
		}
		isVideo = string(content[8:]) == handlerVideo
		return nil
	})
	return isVideo, err
}

// The elements of a WebM on the way to its size (RFC 9559), by the bytes of
// their ids.
const (
	elementHeader        = "\x1A\x45\xDF\xA3"
	elementSegment       = "\x18\x53\x80\x67"
	elementCluster       = "\x1F\x43\xB6\x75"
	elementTracks        = "\x16\x54\xAE\x6B"
	elementTrack         = "\xAE"
	elementVideo         = "\xE0"
	elementPixelWidth    = "\xB0"
	elementPixelHeight   = "\xBA"
	elementDisplayWidth  = "\x54\xB0"
	elementDisplayHeight = "\x54\xBA"
	elementDisplayUnit   = "\x54\xB2"
)

// elementHeaderAt reads an element's id and length. Each says in its first
// byte's leading zeros how many bytes it takes. A length of all ones is one
// the writer did not know, as in a live recording: it runs to the end.
func (c *container) elementHeaderAt(at, end int64) (part, error) {
	id, err := c.variableLengthBytesAt(at)
	if err != nil {
		return part{}, err
	}
	at += int64(len(id))
	length, err := c.variableLengthBytesAt(at)
	if err != nil {
		return part{}, err
	}
	element := part{kind: string(id), start: at + int64(len(length)), end: end}
	valueBits := 7 * len(length)
	if value := unsigned(length) & (1<<valueBits - 1); value != 1<<valueBits-1 {
		element.end = element.start + int64(value) //nolint:gosec // 56 bits at most
	}
	return element, nil
}

func (c *container) variableLengthBytesAt(at int64) ([]byte, error) {
	first, err := c.bytesAt(at, 1)
	if err != nil {
		return nil, err
	}
	count := 1
	for mark := byte(0x80); mark != 0 && first[0]&mark == 0; mark >>= 1 {
		count++
	}
	if count > 8 {
		return nil, fmt.Errorf("%w: a number longer than 8 bytes", ErrNoSize)
	}
	return c.bytesAt(at, count)
}

func unsigned(content []byte) uint64 {
	value := uint64(0)
	for _, each := range content {
		value = value<<8 | uint64(each)
	}
	return value
}

func (c *container) sizeOfWebM(fileSize int64) (width, height int, err error) {
	// The way down: the tracks stand in the segment, before its first cluster of
	// frames.
	within := map[string]bool{elementSegment: true, elementTracks: true, elementTrack: true}
	var look func(element part) (size, error)
	look = func(element part) (size, error) {
		switch {
		case element.kind == elementVideo:
			return c.sizeOfVideoElement(element)
		case element.kind == elementCluster:
			return size{}, fmt.Errorf("%w: no video track before the frames", ErrNoSize)
		case within[element.kind]:
			return c.firstSize(element.start, element.end, look)
		}
		return size{}, nil
	}
	found, err := c.firstSize(0, fileSize, look)
	if err != nil {
		return 0, 0, err
	}
	return found.orNone()
}

// sizeOfVideoElement answers the size the video is meant to be shown at, and
// the size of its frames when it names none in pixels.
func (c *container) sizeOfVideoElement(video part) (size, error) {
	stated := map[string]uint64{}
	err := c.eachPartOf(video.start, video.end, func(element part) error {
		switch element.kind {
		case elementPixelWidth, elementPixelHeight, elementDisplayWidth, elementDisplayHeight, elementDisplayUnit:
		default:
			return nil
		}
		length := element.end - element.start
		if length > 4 {
			return fmt.Errorf("%w: a size of %d bytes", ErrNoSize, length)
		}
		content, err := c.bytesAt(element.start, int(length))
		stated[element.kind] = unsigned(content)
		return err
	})
	if err != nil {
		return size{}, err
	}
	shown := size{width: int(stated[elementDisplayWidth]), height: int(stated[elementDisplayHeight])} //nolint:gosec // 32 bits at most
	const inPixels = 0
	if stated[elementDisplayUnit] == inPixels && shown.width > 0 && shown.height > 0 {
		return shown, nil
	}
	return size{width: int(stated[elementPixelWidth]), height: int(stated[elementPixelHeight])}, nil //nolint:gosec // 32 bits at most
}
