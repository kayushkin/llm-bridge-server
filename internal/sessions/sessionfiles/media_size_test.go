package sessionfiles

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/store"
)

func mediaFile(t *testing.T, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// jpegWithOrientation is a JPEG whose EXIF block says how the camera was held.
func jpegWithOrientation(t *testing.T, width, height int, orientation byte) []byte {
	t.Helper()
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, width, height)), nil); err != nil {
		t.Fatal(err)
	}
	tiff := []byte{'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 0x01, 3, 0, 1, 0, 0, 0, orientation, 0, 0, 0, 0, 0, 0, 0}
	segment := append([]byte("Exif\x00\x00"), tiff...)
	length := len(segment) + 2
	out := append([]byte{0xFF, 0xD8, 0xFF, 0xE1, byte(length >> 8), byte(length)}, segment...)
	return append(out, encoded.Bytes()[2:]...)
}

func TestAPictureIsMeasuredAsABrowserDrawsIt(t *testing.T) {
	var encodedPNG bytes.Buffer
	if err := png.Encode(&encodedPNG, image.NewRGBA(image.Rect(0, 0, 160, 90))); err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		content []byte
		want    store.MediaSize
	}{
		"a PNG":                          {encodedPNG.Bytes(), store.MediaSize{WidthPixels: 160, HeightPixels: 90}},
		"a JPEG held upright":            {jpegWithOrientation(t, 160, 90, 1), store.MediaSize{WidthPixels: 160, HeightPixels: 90}},
		"a JPEG turned upside down":      {jpegWithOrientation(t, 160, 90, 3), store.MediaSize{WidthPixels: 160, HeightPixels: 90}},
		"a JPEG taken on the side":       {jpegWithOrientation(t, 160, 90, 6), store.MediaSize{WidthPixels: 90, HeightPixels: 160}},
		"a JPEG taken on the other side": {jpegWithOrientation(t, 160, 90, 8), store.MediaSize{WidthPixels: 90, HeightPixels: 160}},
	} {
		got, err := mediaSizeAt(mediaFile(t, test.content), "image/png")
		if err != nil || got != test.want {
			t.Errorf("%s: %+v, %v, want %+v", name, got, err, test.want)
		}
	}
	svg := []byte("<svg xmlns='http://www.w3.org/2000/svg'/>")
	for name, test := range map[string]struct {
		mediaType string
		content   []byte
	}{"an SVG": {"image/svg+xml", svg}, "an empty picture": {"image/png", nil}, "an empty video": {"video/mp4", nil}, "a picture called a video": {"video/webm", encodedPNG.Bytes()}} {
		if got, err := mediaSizeAt(mediaFile(t, test.content), test.mediaType); !errors.Is(err, errNotMeasurable) || got != (store.MediaSize{}) {
			t.Errorf("%s: %+v, %v, want errNotMeasurable and no size", name, got, err)
		}
	}
}

// videosize_test.go holds the shapes a video comes in; this is that one is asked.
func TestAVideoIsMeasured(t *testing.T) {
	recording := []byte("\x1A\x45\xDF\xA3\x80" + // the header, empty
		"\x18\x53\x80\x67\x91" + // the segment
		"\x16\x54\xAE\x6B\x8C" + // its tracks
		"\xAE\x8A" + "\xE0\x88" + // one track, a video
		"\xB0\x82\x05\x78" + "\xBA\x82\x03\x5C") // 1400 by 860
	got, err := mediaSizeAt(mediaFile(t, recording), "video/webm")
	if want := (store.MediaSize{WidthPixels: 1400, HeightPixels: 860}); err != nil || got != want {
		t.Errorf("%+v, %v, want %+v", got, err, want)
	}
}
