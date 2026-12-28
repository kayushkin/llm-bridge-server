package sessionfiles

import (
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"log"
	"os"
	"strings"

	_ "golang.org/x/image/webp"

	"github.com/kayushkin/llm-bridge-server/internal/filestorage/exif"
	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// How large a shared picture is, read once from the head of the file and sent
// with its record, so a chat that holds it keeps its place while the picture
// loads and nothing under it moves.

// pictureHeadBytes is how much of a JPEG is read for its EXIF orientation. The
// block is at most 64 KiB and sits at the front, behind a few small ones.
const pictureHeadBytes = 256 << 10

// errNotMeasurable is a picture whose size cannot be told: a type this server
// does not decode, such as SVG, or bytes that are not what they claim to be.
var errNotMeasurable = errors.New("the size of this picture cannot be told")

func isPicture(mediaType string) bool { return strings.HasPrefix(mediaType, "image/") }

// pictureSizeAt reads the size of the picture at path as a browser draws it:
// width and height change places when EXIF says the camera was on its side.
func pictureSizeAt(path string) (store.PictureSize, error) {
	file, err := os.Open(path)
	if err != nil {
		return store.PictureSize{}, err
	}
	defer file.Close()
	config, format, err := image.DecodeConfig(file)
	if err != nil {
		return store.PictureSize{}, fmt.Errorf("%w: %w", errNotMeasurable, err)
	}
	size := store.PictureSize{WidthPixels: config.Width, HeightPixels: config.Height}
	if format != "jpeg" {
		return size, nil
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return store.PictureSize{}, err
	}
	head, err := io.ReadAll(io.LimitReader(file, pictureHeadBytes))
	if err != nil {
		return store.PictureSize{}, err
	}
	facts, err := exif.Read(head)
	if err != nil {
		// A browser ignores an EXIF block it cannot read and draws the picture
		// as stored.
		return size, nil
	}
	if facts.Orientation >= 5 {
		size.WidthPixels, size.HeightPixels = size.HeightPixels, size.WidthPixels
	}
	return size, nil
}

// MeasureStoredPictures reads the size of every picture shared before the
// server kept it. Each is read once: one whose size cannot be told, or whose
// file is gone, is recorded as such.
func (s *Service) MeasureStoredPictures(ctx context.Context) error {
	pictures, err := s.Store.SessionPicturesNotMeasured()
	if err != nil {
		return err
	}
	measured, untold := 0, 0
	for _, picture := range pictures {
		if err := ctx.Err(); err != nil {
			return err
		}
		size, err := pictureSizeAt(picture.Path)
		switch {
		case err == nil:
			measured++
		case errors.Is(err, errNotMeasurable), errors.Is(err, fs.ErrNotExist):
			untold++
		default:
			return fmt.Errorf("measure %s: %w", picture.FileID, err)
		}
		if err := s.Store.SetSessionFilePictureSize(picture.FileID, size); err != nil {
			return err
		}
	}
	if len(pictures) > 0 {
		log.Printf("[session-files] read the size of %d stored pictures; %d have none that can be told", measured, untold)
	}
	return nil
}
