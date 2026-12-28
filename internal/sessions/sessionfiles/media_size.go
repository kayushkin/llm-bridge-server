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
	"github.com/kayushkin/llm-bridge-server/internal/filestorage/videosize"
	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// How large a shared picture or video is, read once from the headers of the file
// and sent with its record, so a chat that holds it keeps its place while the
// file loads and nothing under it moves.

// pictureHeadBytes is how much of a JPEG is read for its EXIF orientation. The
// block is at most 64 KiB and sits at the front, behind a few small ones.
const pictureHeadBytes = 256 << 10

// errNotMeasurable is a file whose size cannot be told: a type this server does
// not read, such as SVG, or bytes that are not what they claim to be.
var errNotMeasurable = errors.New("the size of this file cannot be told")

// mediaSizeAt reads the size of the picture or video at path, whose type is
// mediaType, as a browser draws it.
func mediaSizeAt(path, mediaType string) (store.MediaSize, error) {
	if strings.HasPrefix(mediaType, "video/") {
		return videoSizeAt(path)
	}
	return pictureSizeAt(path)
}

func videoSizeAt(path string) (store.MediaSize, error) {
	file, err := os.Open(path)
	if err != nil {
		return store.MediaSize{}, err
	}
	defer file.Close()
	facts, err := file.Stat()
	if err != nil {
		return store.MediaSize{}, err
	}
	width, height, err := videosize.Read(file, facts.Size())
	if errors.Is(err, videosize.ErrNoSize) {
		return store.MediaSize{}, fmt.Errorf("%w: %w", errNotMeasurable, err)
	}
	return store.MediaSize{WidthPixels: width, HeightPixels: height}, err
}

// pictureSizeAt reads the size of the picture at path as a browser draws it:
// width and height change places when EXIF says the camera was on its side.
func pictureSizeAt(path string) (store.MediaSize, error) {
	file, err := os.Open(path)
	if err != nil {
		return store.MediaSize{}, err
	}
	defer file.Close()
	config, format, err := image.DecodeConfig(file)
	if err != nil {
		return store.MediaSize{}, fmt.Errorf("%w: %w", errNotMeasurable, err)
	}
	size := store.MediaSize{WidthPixels: config.Width, HeightPixels: config.Height}
	if format != "jpeg" {
		return size, nil
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return store.MediaSize{}, err
	}
	head, err := io.ReadAll(io.LimitReader(file, pictureHeadBytes))
	if err != nil {
		return store.MediaSize{}, err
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

// MeasureStoredMedia reads the size of every picture and video shared before
// the server kept it. Each is read once: one whose size cannot be told, or whose
// file is gone, is recorded as such.
func (s *Service) MeasureStoredMedia(ctx context.Context) error {
	unmeasured, err := s.Store.SessionMediaNotMeasured()
	if err != nil {
		return err
	}
	measured, untold := 0, 0
	for _, file := range unmeasured {
		if err := ctx.Err(); err != nil {
			return err
		}
		size, err := mediaSizeAt(file.Path, file.MediaType)
		switch {
		case err == nil:
			measured++
		case errors.Is(err, errNotMeasurable), errors.Is(err, fs.ErrNotExist):
			untold++
		default:
			return fmt.Errorf("measure %s: %w", file.FileID, err)
		}
		if err := s.Store.SetSessionFileMediaSize(file.FileID, size); err != nil {
			return err
		}
	}
	if len(unmeasured) > 0 {
		log.Printf("[session-files] read the size of %d stored pictures and videos; %d have none that can be told", measured, untold)
	}
	return nil
}
