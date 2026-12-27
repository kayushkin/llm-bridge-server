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

// takePictures writes one sheet with every asked subject at every asked view, and,
// when asked, each cell as a picture of its own.
func takePictures(ctx context.Context, path string, asked pictureRequest) ([]string, error) {
	// The stage is the window less the title, the views and the tools.
	page, err := openViewerPage(ctx, path, asked.width, asked.height+190)
	if err != nil {
		return nil, err
	}
	defer page.close()
	var choices []struct {
		Subject string   `json:"subject"`
		Views   []string `json:"views"`
	}
	if err := page.evaluate(ctx, `viewerKit.subjects()`, &choices); err != nil {
		return nil, err
	}
	type cell struct {
		Label string      `json:"label"`
		Show  showRequest `json:"show"`
	}
	// A name nothing answers to is a mistake to hear about, not one to skip.
	var everySubject, everyView []string
	for _, choice := range choices {
		everySubject = append(everySubject, choice.Subject)
		everyView = append(everyView, choice.Views...)
	}
	for _, list := range []struct {
		kind         string
		asked, there []string
	}{{"subject", asked.subjects, everySubject}, {"view", asked.views, everyView}} {
		for _, name := range list.asked {
			if !containsFold(list.there, name) {
				return nil, fmt.Errorf("no %s is named %q; the page has: %s", list.kind, name, describeChoices(choices))
			}
		}
	}
	var cells []cell
	for _, choice := range choices {
		if len(asked.subjects) > 0 && !containsFold(asked.subjects, choice.Subject) {
			continue
		}
		for _, view := range choice.Views {
			if len(asked.views) > 0 && !containsFold(asked.views, view) {
				continue
			}
			show := showRequest{Subject: choice.Subject, View: view, Versions: asked.versions, Look: asked.look, Layout: asked.layout, MeshLines: &asked.meshLines}
			if asked.clip != "" {
				show.Clip, show.Phase = &asked.clip, &asked.phase
			}
			label := view
			if len(choices) > 1 {
				label = choice.Subject + " · " + view
			}
			cells = append(cells, cell{label, show})
		}
	}
	if len(cells) == 0 {
		return nil, fmt.Errorf("nothing matches; the page has: %s", describeChoices(choices))
	}
	if len(cells) > mostSheetCells {
		return nil, fmt.Errorf("that is %d pictures and a sheet holds %d; narrow it with -subjects or -views", len(cells), mostSheetCells)
	}
	if err := os.MkdirAll(asked.folder, 0o755); err != nil {
		return nil, err
	}
	var written []string
	save := func(name, address string) error {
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
			var address string
			if err := page.evaluate(ctx, fmt.Sprintf(`viewerKit.picture(%s)`, show), &address); err != nil {
				return nil, err
			}
			if err := save(fileName(cell.Label)+".png", address); err != nil {
				return nil, err
			}
		}
	}
	listed, err := json.Marshal(cells)
	if err != nil {
		return nil, err
	}
	columns := min(len(cells), max(1, 2000/asked.width))
	cellWidth := asked.width
	if columns == 1 && len(cells) > 3 {
		columns, cellWidth = 2, asked.width/2
	}
	var address string
	if err := page.evaluate(ctx, fmt.Sprintf(`viewerKit.contactSheet(%s, %d, %d)`, listed, cellWidth, columns), &address); err != nil {
		return nil, err
	}
	if err := save("sheet.png", address); err != nil {
		return nil, err
	}
	if faults := page.faultLines(); faults != "" {
		return written, fmt.Errorf("the pictures were taken, and the page had faults:%s", faults)
	}
	return written, nil
}

func containsFold(list []string, value string) bool {
	for _, entry := range list {
		if strings.EqualFold(entry, value) {
			return true
		}
	}
	return false
}

func describeChoices(choices []struct {
	Subject string   `json:"subject"`
	Views   []string `json:"views"`
}) string {
	described := make([]string, len(choices))
	for index, choice := range choices {
		described[index] = fmt.Sprintf("%s (%s)", choice.Subject, strings.Join(choice.Views, ", "))
	}
	return strings.Join(described, "; ")
}

var notInFileName = regexp.MustCompile(`[^\p{L}\p{N}]+`)

func fileName(label string) string {
	name := strings.ReplaceAll(label, "¾", "three-quarter")
	return strings.Trim(strings.ToLower(notInFileName.ReplaceAllString(name, "-")), "-")
}
