package facepasses

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"strconv"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
	"github.com/kayushkin/llm-bridge/msg"
	scaling "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// Sizes of the pictures a photo check shows a model.
const (
	wholePhotoSide  = 1024
	faceTileHeight  = 220
	sheetGap        = 6
	labelTextScale  = 2
	labelLineHeight = 13*labelTextScale + 6
)

// tile is one picture on a sheet with the label written above it.
type tile struct {
	picture image.Image
	label   string
}

// numberedFace is a face with the number its box carries.
type numberedFace struct {
	number int
	face   photos.Face
}

func jpegImage(picture image.Image) (msg.OneShotImage, error) {
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, picture, &jpeg.Options{Quality: 86}); err != nil {
		return msg.OneShotImage{}, err
	}
	return msg.OneShotImage{MediaType: "image/jpeg", DataBase64: base64.StdEncoding.EncodeToString(encoded.Bytes())}, nil
}

// label draws text on a dark strip as wide as the text, at twice the size of
// the built-in font.
func label(text string) image.Image {
	drawer := font.Drawer{Src: image.White, Face: basicfont.Face7x13}
	width := drawer.MeasureString(text).Ceil() + 6
	small := image.NewRGBA(image.Rect(0, 0, width, 16))
	draw.Draw(small, small.Bounds(), image.NewUniform(color.RGBA{20, 20, 20, 255}), image.Point{}, draw.Src)
	drawer.Dst, drawer.Dot = small, fixed.P(3, 12)
	drawer.DrawString(text)
	large := image.NewRGBA(image.Rect(0, 0, width*labelTextScale, 16*labelTextScale))
	scaling.NearestNeighbor.Scale(large, large.Bounds(), small, small.Bounds(), draw.Src, nil)
	return large
}

// sheet lays tiles out in a row, each scaled to one height with its label
// above it.
func sheet(tiles []tile, height int) image.Image {
	type placed struct {
		tile
		mark  image.Image
		width int
	}
	row := make([]placed, 0, len(tiles))
	total := sheetGap
	for _, each := range tiles {
		bounds := each.picture.Bounds()
		width := max(1, bounds.Dx()*height/max(1, bounds.Dy()))
		mark := label(each.label)
		row = append(row, placed{each, mark, width})
		total += max(width, mark.Bounds().Dx()) + sheetGap
	}
	canvas := image.NewRGBA(image.Rect(0, 0, total, height+labelLineHeight+sheetGap))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.RGBA{90, 90, 90, 255}), image.Point{}, draw.Src)
	left := sheetGap
	for _, each := range row {
		draw.Draw(canvas, each.mark.Bounds().Add(image.Pt(left, 0)), each.mark, image.Point{}, draw.Src)
		scaling.CatmullRom.Scale(canvas, image.Rect(left, labelLineHeight, left+each.width, labelLineHeight+height), each.picture, each.picture.Bounds(), draw.Src, nil)
		left += max(each.width, each.mark.Bounds().Dx()) + sheetGap
	}
	return canvas
}

// boxOn turns a face's box, in shares of the photo, into pixels of a picture
// of it, grown by shares of the face's own size on each side.
func boxOn(bounds image.Rectangle, box photos.FaceBox, left, top, right, bottom float64) image.Rectangle {
	width, height := float64(bounds.Dx()), float64(bounds.Dy())
	faceWidth, faceHeight := box.Right-box.Left, box.Bottom-box.Top
	return image.Rect(bounds.Min.X+int((box.Left-left*faceWidth)*width), bounds.Min.Y+int((box.Top-top*faceHeight)*height),
		bounds.Min.X+int((box.Right+right*faceWidth)*width), bounds.Min.Y+int((box.Bottom+bottom*faceHeight)*height)).Intersect(bounds)
}

// cut copies a part of a picture; nil when the part is empty.
func cut(picture image.Image, part image.Rectangle) image.Image {
	if part.Empty() {
		return nil
	}
	copied := image.NewRGBA(image.Rect(0, 0, part.Dx(), part.Dy()))
	draw.Draw(copied, copied.Bounds(), picture, part.Min, draw.Src)
	return copied
}

// faceCut is a face with some room around it.
func faceCut(picture image.Image, box photos.FaceBox) image.Image {
	return cut(picture, boxOn(picture.Bounds(), box, 0.35, 0.35, 0.35, 0.35))
}

// figureCut is a person from above the head to the waist or so, which shows
// what they wore.
func figureCut(picture image.Image, box photos.FaceBox) image.Image {
	return cut(picture, boxOn(picture.Bounds(), box, 1.1, 0.6, 1.1, 2.6))
}

// numberedPhoto is a photo with a numbered box around each face.
func numberedPhoto(picture image.Image, faces []numberedFace) image.Image {
	bounds := picture.Bounds()
	scale := min(1, float64(wholePhotoSide)/float64(max(bounds.Dx(), bounds.Dy())))
	canvas := image.NewRGBA(image.Rect(0, 0, int(float64(bounds.Dx())*scale), int(float64(bounds.Dy())*scale)))
	scaling.CatmullRom.Scale(canvas, canvas.Bounds(), picture, bounds, draw.Src, nil)
	line := image.NewUniform(color.RGBA{255, 210, 0, 255})
	thickness := max(2, canvas.Bounds().Dx()/400)
	for _, each := range faces {
		box := boxOn(canvas.Bounds(), each.face.Box, 0.1, 0.1, 0.1, 0.1)
		for _, edge := range []image.Rectangle{
			image.Rect(box.Min.X, box.Min.Y, box.Max.X, box.Min.Y+thickness), image.Rect(box.Min.X, box.Max.Y-thickness, box.Max.X, box.Max.Y),
			image.Rect(box.Min.X, box.Min.Y, box.Min.X+thickness, box.Max.Y), image.Rect(box.Max.X-thickness, box.Min.Y, box.Max.X, box.Max.Y),
		} {
			draw.Draw(canvas, edge.Intersect(canvas.Bounds()), line, image.Point{}, draw.Src)
		}
		mark := label(strconv.Itoa(each.number))
		at := image.Pt(box.Min.X, box.Min.Y-mark.Bounds().Dy())
		if at.Y < 0 {
			at.Y = min(box.Max.Y, canvas.Bounds().Dy()-mark.Bounds().Dy())
		}
		draw.Draw(canvas, mark.Bounds().Add(at), mark, image.Point{}, draw.Src)
	}
	return canvas
}
