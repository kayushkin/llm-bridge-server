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

func pictureFile(t *testing.T, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "picture")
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
		want    store.PictureSize
	}{
		"a PNG":                          {encodedPNG.Bytes(), store.PictureSize{WidthPixels: 160, HeightPixels: 90}},
		"a JPEG held upright":            {jpegWithOrientation(t, 160, 90, 1), store.PictureSize{WidthPixels: 160, HeightPixels: 90}},
		"a JPEG turned upside down":      {jpegWithOrientation(t, 160, 90, 3), store.PictureSize{WidthPixels: 160, HeightPixels: 90}},
		"a JPEG taken on the side":       {jpegWithOrientation(t, 160, 90, 6), store.PictureSize{WidthPixels: 90, HeightPixels: 160}},
		"a JPEG taken on the other side": {jpegWithOrientation(t, 160, 90, 8), store.PictureSize{WidthPixels: 90, HeightPixels: 160}},
	} {
		got, err := pictureSizeAt(pictureFile(t, test.content))
		if err != nil || got != test.want {
			t.Errorf("%s: %+v, %v, want %+v", name, got, err, test.want)
		}
	}
	for name, content := range map[string][]byte{"an SVG": []byte("<svg xmlns='http://www.w3.org/2000/svg'/>"), "nothing": {}} {
		if got, err := pictureSizeAt(pictureFile(t, content)); !errors.Is(err, errNotMeasurable) || got != (store.PictureSize{}) {
			t.Errorf("%s: %+v, %v, want errNotMeasurable and no size", name, got, err)
		}
	}
}
