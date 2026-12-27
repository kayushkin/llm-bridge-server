package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// openViewerPage opens a built page and waits for its first drawing.
func openViewerPage(ctx context.Context, path string, width, height int) (*browserPage, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	page, err := openBrowserPage(ctx)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*browserPage, error) {
		page.close()
		return nil, err
	}
	if err := page.resize(ctx, width, height, false); err != nil {
		return fail(err)
	}
	if err := page.open(ctx, (&url.URL{Scheme: "file", Path: absolute}).String()); err != nil {
		return fail(err)
	}
	var state string
	const opened = `(async () => {
  if (!window.viewerKit) return 'the page has no viewerKit: its script did not run, or bridge-viewer did not build it'
  try { await viewerKit.ready; return '' } catch (error) { return error.message }
})()`
	if err := page.evaluate(ctx, opened, &state); err != nil {
		return fail(err)
	}
	if state != "" {
		return fail(fmt.Errorf("the viewer did not open: %s%s", state, page.faultLines()))
	}
	return page, nil
}

func (page *browserPage) faultLines() string {
	page.lock.Lock()
	defer page.lock.Unlock()
	if len(page.faults) == 0 {
		return ""
	}
	return "\n  - " + strings.Join(page.faults, "\n  - ")
}

// layoutFaults finds controls a person could not reach.
const layoutFaults = `(() => {
  const faults = []
  if (document.documentElement.scrollWidth > innerWidth) faults.push('the page is wider than the window')
  const stage = document.querySelector('.vk-stage').getBoundingClientRect()
  if (stage.height < innerHeight * 0.35) faults.push('the picture gets only ' + Math.round(stage.height) + ' of ' + innerHeight + ' pixels of height')
  for (const button of document.querySelectorAll('.vk-tools button, .vk-tools select, .vk-pad button')) {
    const box = button.getBoundingClientRect()
    if (box.width && (box.right > innerWidth + 1 || box.bottom > innerHeight + 1 || box.left < -1)) faults.push('"' + (button.getAttribute('aria-label') || button.textContent) + '" is off the screen')
  }
  return faults
})()`

// checkPage opens the page as a computer and as a phone, and writes one picture of
// both for a look.
func checkPage(ctx context.Context, path, picturePath string) error {
	const wide, tall, phoneWide = 1440, 900, 414
	page, err := openViewerPage(ctx, path, wide, tall)
	if err != nil {
		return err
	}
	defer page.close()
	looks := image.NewRGBA(image.Rect(0, 0, wide+20+phoneWide, tall))
	draw.Draw(looks, looks.Bounds(), image.NewUniform(color.RGBA{0x17, 0x30, 0x2f, 0xff}), image.Point{}, draw.Src)
	for _, screen := range []struct {
		name  string
		width int
		at    int
		phone bool
	}{{"computer", wide, 0, false}, {"phone", phoneWide, wide + 20, true}} {
		if err := page.resize(ctx, screen.width, tall, screen.phone); err != nil {
			return err
		}
		// Two frames: one for the page to notice its size, one to be drawn at it.
		if err := page.evaluate(ctx, `new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => done(viewerKit.show({})))))`, nil); err != nil {
			return err
		}
		var faults []string
		if err := page.evaluate(ctx, layoutFaults, &faults); err != nil {
			return err
		}
		for _, fault := range faults {
			page.addFault("on a " + screen.name + ", " + fault)
		}
		taken, err := page.screenshot(ctx)
		if err != nil {
			return err
		}
		picture, err := png.Decode(bytes.NewReader(taken))
		if err != nil {
			return err
		}
		draw.Draw(looks, image.Rect(screen.at, 0, screen.at+screen.width, tall), picture, image.Point{}, draw.Src)
	}
	var written bytes.Buffer
	if err := png.Encode(&written, looks); err != nil {
		return err
	}
	if err := os.WriteFile(picturePath, written.Bytes(), 0o644); err != nil {
		return err
	}
	if faults := page.faultLines(); faults != "" {
		return fmt.Errorf("the page opened with faults:%s", faults)
	}
	return nil
}

// showRequest is ShowRequest in ui/bridge-ui/src/viewerKit/viewer.ts.
type showRequest struct {
	Subject   string   `json:"subject,omitempty"`
	Versions  []string `json:"versions,omitempty"`
	View      string   `json:"view,omitempty"`
	Look      string   `json:"look,omitempty"`
	Layout    string   `json:"layout,omitempty"`
	MeshLines *bool    `json:"meshLines,omitempty"`
	Clip      *string  `json:"clip,omitempty"`
	Phase     *float64 `json:"phase,omitempty"`
}

type pictureRequest struct {
	subjects, views, versions []string
	look, layout, clip        string
	meshLines                 bool
	phase                     float64
	width, height             int
	folder                    string
	separate                  bool
}

const mostSheetCells = 40

// pageSubject is one subject an open page offers, with its views.
type pageSubject struct {
	Subject string   `json:"subject"`
	Views   []string `json:"views"`
}

// sheetCell is one picture to take, and the words above it on the sheet.
type sheetCell struct {
	Label string      `json:"label"`
	Show  showRequest `json:"show"`
}

// takePictures writes one sheet with every asked subject at every asked view, and,
// when asked, each cell as a picture of its own.
func takePictures(ctx context.Context, path string, asked pictureRequest) ([]string, error) {
	// The stage is the window less the title, the views and the tools.
	page, err := openViewerPage(ctx, path, asked.width, asked.height+190)
	if err != nil {
		return nil, err
	}
	defer page.close()
	var there []pageSubject
	if err := page.evaluate(ctx, `viewerKit.subjects()`, &there); err != nil {
		return nil, err
	}
	cells, err := asked.cells(there)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(asked.folder, 0o755); err != nil {
		return nil, err
	}
	var written []string
	// take saves the picture an expression answers as a data address.
	take := func(name, expression string) error {
		var address string
		if err := page.evaluate(ctx, expression, &address); err != nil {
			return err
		}
		contents, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(address, "data:image/png;base64,"))
		if err != nil {
			return err
		}
		target := filepath.Join(asked.folder, name)
		written = append(written, target)
		return os.WriteFile(target, contents, 0o644)
	}
	if asked.separate {
		for _, cell := range cells {
			show, err := json.Marshal(cell.Show)
			if err != nil {
				return nil, err
			}
			if err := take(fileName(cell.Label)+".png", fmt.Sprintf(`viewerKit.picture(%s)`, show)); err != nil {
				return nil, err
			}
		}
	}
	listed, err := json.Marshal(cells)
	if err != nil {
		return nil, err
	}
	columns, cellWidth := min(len(cells), max(1, 2000/asked.width)), asked.width
	if columns == 1 && len(cells) > 3 {
		columns, cellWidth = 2, asked.width/2
	}
	if err := take("sheet.png", fmt.Sprintf(`viewerKit.contactSheet(%s, %d, %d)`, listed, cellWidth, columns)); err != nil {
		return nil, err
	}
	if faults := page.faultLines(); faults != "" {
		return written, fmt.Errorf("the pictures were taken, and the page had faults:%s", faults)
	}
	return written, nil
}

// cells lists the pictures to take of what a page offers. A name nothing answers
// to is a mistake to hear about, not one to skip.
func (asked pictureRequest) cells(there []pageSubject) ([]sheetCell, error) {
	var subjects, views []string
	for _, subject := range there {
		subjects = append(subjects, subject.Subject)
		views = append(views, subject.Views...)
	}
	for _, name := range asked.subjects {
		if !containsFold(subjects, name) {
			return nil, fmt.Errorf("no subject is named %q; the page has: %s", name, describeSubjects(there))
		}
	}
	for _, name := range asked.views {
		if !containsFold(views, name) {
			return nil, fmt.Errorf("no view is named %q; the page has: %s", name, describeSubjects(there))
		}
	}
	var cells []sheetCell
	for _, subject := range there {
		if len(asked.subjects) > 0 && !containsFold(asked.subjects, subject.Subject) {
			continue
		}
		for _, view := range subject.Views {
			if len(asked.views) > 0 && !containsFold(asked.views, view) {
				continue
			}
			label := view
			if len(there) > 1 {
				label = subject.Subject + " · " + view
			}
			cells = append(cells, sheetCell{Label: label, Show: asked.show(subject.Subject, view)})
		}
	}
	if len(cells) == 0 {
		return nil, fmt.Errorf("nothing matches; the page has: %s", describeSubjects(there))
	}
	if len(cells) > mostSheetCells {
		return nil, fmt.Errorf("that is %d pictures and a sheet holds %d; narrow it with -subjects or -views", len(cells), mostSheetCells)
	}
	return cells, nil
}

func (asked pictureRequest) show(subject, view string) showRequest {
	show := showRequest{Subject: subject, View: view, Versions: asked.versions, Look: asked.look, Layout: asked.layout, MeshLines: &asked.meshLines}
	if asked.clip != "" {
		show.Clip, show.Phase = &asked.clip, &asked.phase
	}
	return show
}

func containsFold(list []string, value string) bool {
	for _, entry := range list {
		if strings.EqualFold(entry, value) {
			return true
		}
	}
	return false
}

func describeSubjects(there []pageSubject) string {
	described := make([]string, len(there))
	for index, subject := range there {
		described[index] = fmt.Sprintf("%s (%s)", subject.Subject, strings.Join(subject.Views, ", "))
	}
	return strings.Join(described, "; ")
}

var notInFileName = regexp.MustCompile(`[^\p{L}\p{N}]+`)

func fileName(label string) string {
	name := strings.ReplaceAll(label, "¾", "three-quarter")
	return strings.Trim(strings.ToLower(notInFileName.ReplaceAllString(name, "-")), "-")
}
