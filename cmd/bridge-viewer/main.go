// Command bridge-viewer makes an interactive viewer for 3D models and pictures: one
// HTML file that holds everything it shows. The viewer itself is
// ui/bridge-ui/src/viewerKit; a page is that viewer with a description and the files it
// names, so every page gets the same controls and a session writes no page code.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const usage = `bridge-viewer — an interactive page for 3D models and pictures, with no page code to write.

  bridge-viewer build <files…>            a page that shows .glb files and pictures side by side
  bridge-viewer build viewer.json         a page from a description: subjects, versions, views, notes
  bridge-viewer init <files…>             write a viewer.json to edit
  bridge-viewer describe <model.glb…>     the parts, clips, shapes and bones a description can name
  bridge-viewer pictures <page or files>  stills of any views, on one sheet
  bridge-viewer check <page.html>         open a page in Chrome and report what is wrong
  bridge-viewer features                  what a viewer can do, and how to turn it off

build checks the page in Chrome, writes <page>.check.png to look at, and with --share puts the
page in this session's chat. Run "bridge-viewer <command> -h" for its options.
`

func main() {
	if len(os.Args) < 2 || os.Args[1] == "-h" || os.Args[1] == "--help" || os.Args[1] == "help" {
		fmt.Print(usage)
		return
	}
	commands := map[string]func([]string, io.Writer) error{
		"build": runBuild, "init": runInit, "describe": runDescribe, "pictures": runPictures, "check": runCheck, "features": runFeatures,
	}
	run, known := commands[os.Args[1]]
	if !known {
		fmt.Fprintf(os.Stderr, "bridge-viewer: no command is named %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err := run(os.Args[2:], os.Stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintf(os.Stderr, "bridge-viewer: %v\n", err)
		os.Exit(1)
	}
}

// parse reads flags wherever they stand among the file names.
func parse(flags *flag.FlagSet, arguments []string) ([]string, error) {
	var names []string
	for {
		if err := flags.Parse(arguments); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return names, nil
		}
		names = append(names, flags.Arg(0))
		arguments = flags.Args()[1:]
	}
}

func newFlags(name, shape string) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "bridge-viewer %s %s\n", name, shape)
		flags.PrintDefaults()
	}
	return flags
}

func commaList(text string) []string {
	var list []string
	for entry := range strings.SplitSeq(text, ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			list = append(list, entry)
		}
	}
	return list
}

const chromeTime = 3 * time.Minute

func chromeContext() (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(context.Background(), chromeTime, fmt.Errorf("the page was not done after %s", chromeTime))
}

func runBuild(arguments []string, out io.Writer) error {
	flags := newFlags("build", "<viewer.json | files…> [options]")
	output := flags.String("o", "", "the page to write (default: named after the title)")
	title := flags.String("title", "", "the title, in place of the description's")
	skipCheck := flags.Bool("no-check", false, "do not open the page in Chrome")
	share := flags.Bool("share", false, "put the page in this session's chat")
	paths, err := parse(flags, arguments)
	if err != nil {
		return err
	}
	source, err := readSource(paths, *title)
	if err != nil {
		return err
	}
	page, err := buildPage(source)
	if err != nil {
		return err
	}
	if *output == "" {
		*output = fileName(source.description.Title) + ".html"
	}
	if err := os.WriteFile(*output, page, 0o644); err != nil {
		return err
	}
	total := 0
	for _, contents := range source.files {
		total += len(contents)
	}
	fmt.Fprintf(out, "%s: %s, from %s in %d file(s)\n", *output, megabytes(len(page)), megabytes(total), len(source.files))
	if !*skipCheck {
		if err := checkAndReport(*output, out); err != nil {
			return err
		}
	}
	if !*share {
		return nil
	}
	return shareFile(*output, out)
}

func megabytes(bytes int) string {
	return fmt.Sprintf("%.1f MB", float64(bytes)/(1<<20))
}

func checkAndReport(path string, out io.Writer) error {
	ctx, cancel := chromeContext()
	defer cancel()
	picture := strings.TrimSuffix(path, filepath.Ext(path)) + ".check.png"
	started := time.Now()
	err := checkPage(ctx, path, picture)
	if errors.Is(err, errNoChrome) {
		fmt.Fprintf(out, "NOT CHECKED: %v\n", err)
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "checked on a computer and a phone in %.0f s: no errors; look at %s\n", time.Since(started).Seconds(), picture)
	return nil
}

func shareFile(path string, out io.Writer) error {
	answer, err := exec.Command("bridge-share-file", path).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return fmt.Errorf("bridge-share-file: %w: %s%s", err, exit.Stderr, answer)
		}
		return fmt.Errorf("bridge-share-file: %w", err)
	}
	var record struct {
		FileID string `json:"file_id"`
	}
	if err := json.Unmarshal(answer, &record); err != nil || record.FileID == "" {
		return fmt.Errorf("bridge-share-file answered without a file id: %s", answer)
	}
	fmt.Fprintf(out, "shared as %s: write that id in your reply, where the viewer should appear\n", record.FileID)
	return nil
}

func runInit(arguments []string, out io.Writer) error {
	flags := newFlags("init", "<files…> [options]")
	output := flags.String("o", "viewer.json", "the description to write")
	title := flags.String("title", "", "the title")
	paths, err := parse(flags, arguments)
	if err != nil {
		return err
	}
	description, err := describeFiles(paths)
	if err != nil {
		return err
	}
	if *title != "" {
		description.Title = *title
	}
	// Names are read from beside the description, wherever this was run.
	folder, err := filepath.Abs(filepath.Dir(*output))
	if err != nil {
		return err
	}
	for index := range description.Subjects[0].Versions {
		version := &description.Subjects[0].Versions[index]
		for _, name := range []*string{&version.Model, &version.Picture} {
			if *name == "" {
				continue
			}
			absolute, err := filepath.Abs(*name)
			if err != nil {
				return err
			}
			if *name, err = filepath.Rel(folder, absolute); err != nil {
				return err
			}
		}
	}
	description.Views = readVocabulary().Views
	written, err := json.MarshalIndent(description, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := file.Write(append(written, '\n')); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	fmt.Fprintf(out, "wrote %s; edit it, then run: bridge-viewer build %s --share\n", *output, *output)
	return nil
}

func runDescribe(arguments []string, out io.Writer) error {
	paths, err := parse(newFlags("describe", "<model.glb…>"), arguments)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return errors.New("name at least one .glb")
	}
	for _, path := range paths {
		contents, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		read, err := readModel(contents)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		writeModelReport(out, path, read)
	}
	return nil
}

func runPictures(arguments []string, out io.Writer) error {
	flags := newFlags("pictures", "<page.html | viewer.json | files…> [options]")
	asked := pictureRequest{}
	flags.StringVar(&asked.folder, "to", "viewer-pictures", "the folder to write to")
	subjects := flags.String("subjects", "", "only these, by name, with commas between")
	views := flags.String("views", "", "only these views, with commas between")
	versions := flags.String("versions", "", "only these versions, with commas between")
	flags.StringVar(&asked.look, "look", "", "painted, clay, flat, normals, checker or see-through")
	flags.StringVar(&asked.layout, "layout", "", "side-by-side, overlay, outline or difference")
	flags.StringVar(&asked.clip, "clip", "", "an animation to pose the model with")
	flags.Float64Var(&asked.phase, "phase", 0.5, "how far through the animation, 0 to 1")
	flags.BoolVar(&asked.meshLines, "mesh-lines", false, "draw the triangle edges")
	flags.BoolVar(&asked.separate, "separate", false, "also write each view as a picture of its own")
	flags.IntVar(&asked.width, "width", 0, "width of one view in pixels (default: 420 for each version)")
	flags.IntVar(&asked.height, "height", 640, "height of one view in pixels")
	paths, err := parse(flags, arguments)
	if err != nil {
		return err
	}
	asked.subjects, asked.views, asked.versions = commaList(*subjects), commaList(*views), commaList(*versions)
	page, most := "", len(asked.versions)
	if len(paths) == 1 && strings.EqualFold(filepath.Ext(paths[0]), ".html") {
		page = paths[0]
		most = max(most, 2)
	} else {
		source, err := readSource(paths, "")
		if err != nil {
			return err
		}
		if page, err = writeTemporaryPage(source); err != nil {
			return err
		}
		defer os.Remove(page)
		if most == 0 {
			most = source.description.mostVersions()
		}
	}
	if asked.width == 0 {
		if asked.layout != "" && asked.layout != "side-by-side" {
			most = 1
		}
		asked.width = 420 * max(1, most)
	}
	ctx, cancel := chromeContext()
	defer cancel()
	written, err := takePictures(ctx, page, asked)
	for _, path := range written {
		fmt.Fprintln(out, path)
	}
	return err
}

func writeTemporaryPage(source *viewerSource) (string, error) {
	built, err := buildPage(source)
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp("", "bridge-viewer-*.html")
	if err != nil {
		return "", err
	}
	_, err = file.Write(built)
	if err = errors.Join(err, file.Close()); err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

// mostVersions is how many versions the fullest subject has.
func (description viewerDescription) mostVersions() int {
	most := 0
	for _, subject := range description.Subjects {
		most = max(most, len(subject.Versions))
	}
	return most
}

func runCheck(arguments []string, out io.Writer) error {
	paths, err := parse(newFlags("check", "<page.html>"), arguments)
	if err != nil {
		return err
	}
	if len(paths) != 1 {
		return errors.New("name one page")
	}
	return checkAndReport(paths[0], out)
}

func runFeatures(arguments []string, out io.Writer) error {
	if _, err := parse(newFlags("features", ""), arguments); err != nil {
		return err
	}
	vocabulary := readVocabulary()
	fmt.Fprintln(out, `Every feature is on. Turn one off in viewer.json with "features": {"name": false}.`)
	for _, name := range sortedKeys(vocabulary.Features) {
		fmt.Fprintf(out, "  %-12s %s\n", name, vocabulary.Features[name])
	}
	for _, list := range []struct {
		name    string
		choices []labeledChoice
	}{{"start.look", vocabulary.Looks}, {"start.layout", vocabulary.Layouts}, {"start.lighting", vocabulary.Lightings}, {"start.lens", vocabulary.Lenses}} {
		fmt.Fprintf(out, "%s: %s\n", list.name, joinValues(list.choices))
	}
	fmt.Fprint(out, "standard views:")
	for _, view := range vocabulary.Views {
		fmt.Fprintf(out, " %s (yaw %g, pitch %g);", view.Name, *view.Yaw, *view.Pitch)
	}
	fmt.Fprintln(out)
	return nil
}
