package videosize

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

func joined(contents ...[]byte) []byte { return bytes.Join(contents, nil) }

func number32(value uint32) []byte { return binary.BigEndian.AppendUint32(nil, value) }

func box(kind string, contents ...[]byte) []byte {
	content := joined(contents...)
	return joined(number32(uint32(len(content)+8)), []byte(kind), content)
}

var (
	upright     = [9]uint32{1 << 16, 0, 0, 0, 1 << 16, 0, 0, 0, 1 << 30}
	quarterTurn = [9]uint32{0, 1 << 16, 0, 0xFFFF0000, 0, 0, 1 << 16, 0, 1 << 30}
	halfTurn    = [9]uint32{0xFFFF0000, 0, 0, 0, 0xFFFF0000, 0, 0, 0, 1 << 30}
)

func track(handler string, version byte, matrix [9]uint32, width, height uint32) []byte {
	before := 40
	if version == 1 {
		before = 52
	}
	header := make([]byte, before)
	header[0] = version
	for _, value := range matrix {
		header = append(header, number32(value)...)
	}
	header = append(header, joined(number32(width<<16), number32(height<<16))...)
	return box("trak", box("tkhd", header), box("mdia", box("mdhd", make([]byte, 24)), box("hdlr", make([]byte, 8), []byte(handler), make([]byte, 13))))
}

func mp4(parts ...[]byte) []byte {
	return joined(box("ftyp", []byte("isom\x00\x00\x02\x00")), joined(parts...))
}

// element is one of WebM's, with its length in one byte, or in eight.
func element(id string, contents ...[]byte) []byte {
	content := joined(contents...)
	if len(content) < 127 {
		return joined([]byte(id), []byte{0x80 | byte(len(content))}, content)
	}
	return joined([]byte(id), binary.BigEndian.AppendUint64(nil, 1<<56|uint64(len(content))), content)
}

// elementOfUnknownLength is one a live recording never went back to finish.
func elementOfUnknownLength(id string, contents ...[]byte) []byte {
	return joined([]byte(id), []byte{0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, joined(contents...))
}

func webm(segment ...[]byte) []byte {
	return joined(element(elementHeader, element("\x42\x82", []byte("webm"))), elementOfUnknownLength(elementSegment, segment...))
}

func pixels(width, height uint16) []byte {
	return joined(element(elementPixelWidth, binary.BigEndian.AppendUint16(nil, width)), element(elementPixelHeight, binary.BigEndian.AppendUint16(nil, height)))
}

func shownAt(width, height uint16) []byte {
	return joined(element(elementDisplayWidth, binary.BigEndian.AppendUint16(nil, width)), element(elementDisplayHeight, binary.BigEndian.AppendUint16(nil, height)))
}

func TestAVideoIsReadAsABrowserDrawsIt(t *testing.T) {
	sound := track("soun", 0, upright, 0, 0)
	frames := box("mdat", make([]byte, 300))
	longFrames := joined(number32(1), []byte("mdat"), binary.BigEndian.AppendUint64(nil, 316), make([]byte, 300))
	webmSound := element(elementTrack, element("\x83", []byte{2}))
	cluster := elementOfUnknownLength(elementCluster, make([]byte, 40))
	for name, test := range map[string]struct {
		content       []byte
		width, height int
	}{
		"an MP4":                              {mp4(box("moov", box("mvhd", make([]byte, 100)), track("vide", 0, upright, 1400, 860)), frames), 1400, 860},
		"its headers after its frames":        {mp4(frames, box("moov", track("vide", 0, upright, 1400, 860))), 1400, 860},
		"after frames of a 64-bit length":     {mp4(longFrames, box("moov", track("vide", 0, upright, 1400, 860))), 1400, 860},
		"64-bit times":                        {mp4(box("moov", track("vide", 1, upright, 1400, 860))), 1400, 860},
		"its sound first":                     {mp4(box("moov", sound, track("vide", 0, upright, 1400, 860))), 1400, 860},
		"a camera on its side":                {mp4(box("moov", track("vide", 0, quarterTurn, 1920, 1080))), 1080, 1920},
		"a camera upside down":                {mp4(box("moov", track("vide", 0, halfTurn, 1920, 1080))), 1920, 1080},
		"an old QuickTime with no ftyp":       {box("moov", track("vide", 0, upright, 320, 240)), 320, 240},
		"a WebM":                              {webm(element(elementTracks, webmSound, element(elementTrack, element(elementVideo, pixels(1280, 720)))), cluster), 1280, 720},
		"a WebM shown wider than its frames":  {webm(element(elementTracks, element(elementTrack, element(elementVideo, pixels(1000, 642), shownAt(1200, 642)))), cluster), 1200, 642},
		"a WebM that names a shape, no size":  {webm(element(elementTracks, element(elementTrack, element(elementVideo, pixels(1280, 720), shownAt(16, 9), element(elementDisplayUnit, []byte{3})))), cluster), 1280, 720},
		"a WebM with a long part before that": {webm(element("\xEC", make([]byte, 500)), element(elementTracks, element(elementTrack, element(elementVideo, pixels(1280, 720)))), cluster), 1280, 720},
	} {
		width, height, err := Read(bytes.NewReader(test.content), int64(len(test.content)))
		if err != nil || width != test.width || height != test.height {
			t.Errorf("%s: %dx%d, %v, want %dx%d", name, width, height, err, test.width, test.height)
		}
	}
}

func TestAFileWithNoVideoSizeSaysSo(t *testing.T) {
	whole := mp4(box("moov", track("vide", 0, upright, 1400, 860)))
	for name, content := range map[string][]byte{
		"nothing":                          {},
		"text":                             []byte("not a video at all"),
		"sound alone":                      mp4(box("moov", track("soun", 0, upright, 0, 0))),
		"an MP4 with no movie":             mp4(box("mdat", make([]byte, 20))),
		"an MP4 cut short":                 whole[:len(whole)-40],
		"a box shorter than its header":    mp4(joined(number32(3), []byte("free"), make([]byte, 20))),
		"a 64-bit length past every file":  mp4(joined(number32(1), []byte("free"), bytes.Repeat([]byte{0xFF}, 8), make([]byte, 20))),
		"more boxes than any video has":    mp4(bytes.Repeat(box("free"), maximumParts+1)),
		"a WebM of sound":                  webm(element(elementTracks, element(elementTrack, element("\x83", []byte{2}))), elementOfUnknownLength(elementCluster, make([]byte, 40))),
		"a WebM whose width takes 5 bytes": webm(element(elementTracks, element(elementTrack, element(elementVideo, element(elementPixelWidth, make([]byte, 5)))))),
		"a WebM id of no length":           joined([]byte(elementHeader), []byte{0x80}, make([]byte, 20)),
	} {
		if width, height, err := Read(bytes.NewReader(content), int64(len(content))); !errors.Is(err, ErrNoSize) || width != 0 || height != 0 {
			t.Errorf("%s: %dx%d, %v, want ErrNoSize", name, width, height, err)
		}
	}
}

type brokenDisk struct{}

var errDisk = errors.New("the disk failed")

func (brokenDisk) ReadAt([]byte, int64) (int, error) { return 0, errDisk }

func TestAFailedReadIsNotCalledAFileWithoutASize(t *testing.T) {
	if _, _, err := Read(brokenDisk{}, 100); !errors.Is(err, errDisk) || errors.Is(err, ErrNoSize) {
		t.Errorf("error = %v, want the disk's own", err)
	}
}

// No bytes may make the reader fail loudly or run on.
func FuzzRead(f *testing.F) {
	f.Add(mp4(box("moov", track("vide", 0, quarterTurn, 1400, 860))))
	f.Add(webm(element(elementTracks, element(elementTrack, element(elementVideo, pixels(1280, 720))))))
	f.Fuzz(func(t *testing.T, content []byte) {
		width, height, err := Read(bytes.NewReader(content), int64(len(content)))
		if (err == nil) != (width > 0 && height > 0) {
			t.Errorf("%dx%d, %v", width, height, err)
		}
	})
}
