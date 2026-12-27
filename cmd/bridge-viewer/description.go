package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/kayushkin/llm-bridge-server/ui"
)

// A description says what a viewer shows. These types mirror
// ui/bridge-ui/src/viewerKit/viewerDescription.ts, whose comments say what each
// field does. Script is the one addition: it names a file this command puts in
// the page and does not pass on.
type viewDescription struct {
	Name   string    `json:"name"`
	Yaw    *float64  `json:"yaw,omitempty"`
	Pitch  *float64  `json:"pitch,omitempty"`
	Target []float64 `json:"target,omitempty"`
	Size   *float64  `json:"size,omitempty"`
	Part   string    `json:"part,omitempty"`
}

type versionDescription struct {
	Name     string               `json:"name"`
	Note     string               `json:"note,omitempty"`
	Model    string               `json:"model,omitempty"`
	Picture  string               `json:"picture,omitempty"`
	Pictures map[string]string    `json:"pictures,omitempty"`
	Crops    map[string][]float64 `json:"crops,omitempty"`
}

type subjectDescription struct {
	Name     string               `json:"name"`
	Note     string               `json:"note,omitempty"`
	Versions []versionDescription `json:"versions"`
	Views    []viewDescription    `json:"views,omitempty"`
}

type startDescription struct {
	Subject    string   `json:"subject,omitempty"`
	Versions   []string `json:"versions,omitempty"`
	View       string   `json:"view,omitempty"`
	Layout     string   `json:"layout,omitempty"`
	Look       string   `json:"look,omitempty"`
	Lighting   string   `json:"lighting,omitempty"`
	Lens       string   `json:"lens,omitempty"`
	Background string   `json:"background,omitempty"`
	Clip       string   `json:"clip,omitempty"`
	Play       bool     `json:"play,omitempty"`
}

type viewerDescription struct {
	Title       string               `json:"title"`
	Eyebrow     string               `json:"eyebrow,omitempty"`
	Description string               `json:"description,omitempty"`
	Unit        string               `json:"unit,omitempty"`
	Subjects    []subjectDescription `json:"subjects"`
	Views       []viewDescription    `json:"views,omitempty"`
	Start       *startDescription    `json:"start,omitempty"`
	Parts       map[string][]string  `json:"parts,omitempty"`
	Features    map[string]bool      `json:"features,omitempty"`
	Script      string               `json:"script,omitempty"`
}

type labeledChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// viewerVocabulary is everything a description may choose from.
type viewerVocabulary struct {
	Features  map[string]string `json:"features"`
	Looks     []labeledChoice   `json:"looks"`
	Layouts   []labeledChoice   `json:"layouts"`
	Lightings []labeledChoice   `json:"lightings"`
	Lenses    []labeledChoice   `json:"lenses"`
	Views     []viewDescription `json:"views"`
	HeadViews []viewDescription `json:"headViews"`
}

func readVocabulary() viewerVocabulary {
	var vocabulary viewerVocabulary
	if err := json.Unmarshal(ui.ViewerVocabulary, &vocabulary); err != nil {
		panic("the viewer's vocabulary.json is not valid: " + err.Error())
	}
	return vocabulary
}

// viewerSource is a description with the bytes of every file it names.
type viewerSource struct {
	description viewerDescription
	files       map[string][]byte
	script      []byte
}

// readSource reads a description, or makes one from a list of models and
// pictures. File names in a description are relative to the description.
func readSource(paths []string, title string) (*viewerSource, error) {
	if len(paths) == 0 {
		return nil, errors.New("name a viewer.json, or the .glb and picture files to show")
	}
	var description viewerDescription
	folder := ""
	if len(paths) == 1 && strings.EqualFold(filepath.Ext(paths[0]), ".json") {
		written, err := os.ReadFile(paths[0])
		if err != nil {
			return nil, err
		}
		decoder := json.NewDecoder(bytes.NewReader(written))
		// A misspelled field would otherwise be a feature that silently never shows.
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&description); err != nil {
			return nil, fmt.Errorf("%s: %w", paths[0], err)
		}
		if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s holds something after the description", paths[0])
		}
		folder = filepath.Dir(paths[0])
	} else {
		var err error
		if description, err = describeFiles(paths); err != nil {
			return nil, err
		}
	}
	if title != "" {
		description.Title = title
	}
	source := &viewerSource{description: description, files: map[string][]byte{}}
	problems := source.readFiles(folder)
	problems = append(problems, source.check()...)
	if len(problems) > 0 {
		return nil, fmt.Errorf("the description has %d problem(s):\n  - %s", len(problems), strings.Join(problems, "\n  - "))
	}
	return source, nil
}

// describeFiles gives one subject with a version for each file, in the order given.
func describeFiles(paths []string) (viewerDescription, error) {
	subject := subjectDescription{}
	for _, path := range paths {
		name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		version := versionDescription{Name: name}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".glb":
			version.Model = path
		case ".png", ".jpg", ".jpeg", ".webp", ".svg":
			version.Picture = path
		default:
			return viewerDescription{}, fmt.Errorf("%s is neither a .glb nor a picture; convert it, or name a .json description by itself", path)
		}
		if slices.ContainsFunc(subject.Versions, func(other versionDescription) bool { return other.Name == name }) {
			version.Name = filepath.Join(filepath.Base(filepath.Dir(path)), name)
		}
		subject.Versions = append(subject.Versions, version)
	}
	subject.Name = subject.Versions[0].Name
	return viewerDescription{Title: subject.Name, Subjects: []subjectDescription{subject}}, nil
}

// readFiles reads every file the description names, once each.
func (source *viewerSource) readFiles(folder string) (problems []string) {
	read := func(path string) []byte {
		if !filepath.IsAbs(path) {
			path = filepath.Join(folder, path)
		}
		contents, err := os.ReadFile(path)
		if err != nil {
			problems = append(problems, err.Error())
			return nil
		}
		return contents
	}
	add := func(name string, isModel bool) {
		if name == "" || source.files[name] != nil {
			return
		}
		contents := read(name)
		if contents == nil {
			return
		}
		source.files[name] = contents
		if isModel {
			if _, err := readModel(contents); err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", name, err))
			}
		} else if kind := http.DetectContentType(contents); !strings.HasPrefix(kind, "image/") && !strings.EqualFold(filepath.Ext(name), ".svg") {
			problems = append(problems, fmt.Sprintf("%s is %s, not a picture", name, kind))
		}
	}
	for _, subject := range source.description.Subjects {
		for _, version := range subject.Versions {
			add(version.Model, true)
			add(version.Picture, false)
			for _, view := range sortedKeys(version.Pictures) {
				add(version.Pictures[view], false)
			}
		}
	}
	if script := source.description.Script; script != "" {
		source.script = read(script)
	}
	return problems
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func repeatedNames(names []string) []string {
	seen := map[string]int{}
	for _, name := range names {
		seen[name]++
	}
	var repeated []string
	for _, name := range sortedKeys(seen) {
		if seen[name] > 1 {
			repeated = append(repeated, name)
		}
	}
	return repeated
}

// check returns every fault at once, so one edit can fix them all.
func (source *viewerSource) check() (problems []string) {
	say := func(format string, values ...any) { problems = append(problems, fmt.Sprintf(format, values...)) }
	vocabulary := readVocabulary()
	description := source.description
	if strings.TrimSpace(description.Title) == "" {
		say("title is missing")
	}
	if len(description.Subjects) == 0 {
		say("subjects is empty; one subject is one character or object, with its versions")
	}
	for _, name := range sortedKeys(description.Features) {
		if _, known := vocabulary.Features[name]; !known {
			say("no feature is named %q; there are: %s", name, strings.Join(sortedKeys(vocabulary.Features), ", "))
		}
	}
	viewNames := func(where string, views []viewDescription) []string {
		names := make([]string, 0, len(views))
		for index, view := range views {
			if view.Name == "" {
				say("%s view %d has no name", where, index+1)
			}
			if strings.Contains(view.Name, ",") {
				say("%s view %q: leave the comma out, since `bridge-viewer pictures -views` puts commas between names", where, view.Name)
			}
			if view.Target != nil && len(view.Target) != 3 {
				say("%s view %q: target is x, y, z", where, view.Name)
			}
			if view.Size != nil && *view.Size <= 0 {
				say("%s view %q: size must be above 0", where, view.Name)
			}
			names = append(names, view.Name)
		}
		for _, name := range repeatedNames(names) {
			say("%s has two views named %q", where, name)
		}
		return names
	}
	shared := viewNames("the description", description.Views)
	if len(description.Views) == 0 {
		shared = viewNames("vocabulary", append(slices.Clone(vocabulary.Views), vocabulary.HeadViews...))
	}
	var subjectNames, partNames, everyView, clipNames []string
	for _, subject := range description.Subjects {
		subjectNames = append(subjectNames, subject.Name)
		if subject.Name == "" {
			say("a subject has no name")
		}
		if len(subject.Versions) == 0 {
			say("%s has no versions", subject.Name)
		}
		views := shared
		if len(subject.Views) > 0 {
			views = viewNames(subject.Name, subject.Views)
		}
		everyView = append(everyView, views...)
		var versionNames []string
		for _, version := range subject.Versions {
			where := subject.Name + " / " + version.Name
			versionNames = append(versionNames, version.Name)
			if version.Name == "" {
				say("a version of %s has no name", subject.Name)
			}
			if version.Model == "" && version.Picture == "" && len(version.Pictures) == 0 {
				say("%s names no model and no picture", where)
			}
			if len(version.Crops) > 0 && version.Picture == "" {
				say("%s has crops and no picture to crop", where)
			}
			for _, view := range sortedKeys(version.Crops) {
				if !slices.Contains(views, view) {
					say("%s crops for view %q, which it does not have; it has: %s", where, view, strings.Join(views, ", "))
				}
				if crop := version.Crops[view]; len(crop) != 4 || crop[2] <= 0 || crop[3] <= 0 {
					say("%s: a crop is x, y, width, height in the picture's pixels", where)
				}
			}
			for _, view := range sortedKeys(version.Pictures) {
				if !slices.Contains(views, view) {
					say("%s has a picture for view %q, which it does not have; it has: %s", where, view, strings.Join(views, ", "))
				}
			}
			if model, err := readModel(source.files[version.Model]); version.Model != "" && err == nil {
				for _, part := range model.parts() {
					partNames = append(partNames, part.name)
				}
				clipNames = append(clipNames, model.clipNames()...)
			}
		}
		for _, name := range repeatedNames(versionNames) {
			say("%s has two versions named %q", subject.Name, name)
		}
	}
	for _, name := range repeatedNames(subjectNames) {
		say("two subjects are named %q", name)
	}
	for _, group := range sortedKeys(description.Parts) {
		for _, pattern := range description.Parts[group] {
			if !slices.ContainsFunc(partNames, func(name string) bool { return matchesPartName(pattern, name) }) {
				say("parts %q: no part is named %q; run `bridge-viewer describe` on the model to list them", group, pattern)
			}
		}
	}
	if start := description.Start; start != nil {
		oneOf := func(field, value string, choices []labeledChoice) {
			if value == "" || slices.ContainsFunc(choices, func(choice labeledChoice) bool { return choice.Value == value }) {
				return
			}
			say("start.%s is %q; it can be: %s", field, value, joinValues(choices))
		}
		oneOf("look", start.Look, vocabulary.Looks)
		oneOf("layout", start.Layout, vocabulary.Layouts)
		oneOf("lighting", start.Lighting, vocabulary.Lightings)
		oneOf("lens", start.Lens, vocabulary.Lenses)
		if start.Subject != "" && !slices.Contains(subjectNames, start.Subject) {
			say("start.subject is %q; the subjects are: %s", start.Subject, strings.Join(subjectNames, ", "))
		}
		if start.View != "" && !slices.Contains(everyView, start.View) {
			say("start.view is %q; the views are: %s", start.View, strings.Join(shared, ", "))
		}
		if start.Clip != "" && !slices.Contains(clipNames, start.Clip) {
			say("start.clip is %q; the clips are: %s", start.Clip, strings.Join(clipNames, ", "))
		}
	}
	return problems
}

func joinValues(choices []labeledChoice) string {
	values := make([]string, len(choices))
	for index, choice := range choices {
		values[index] = choice.Value
	}
	return strings.Join(values, ", ")
}

func matchesPartName(pattern, name string) bool {
	if start, starred := strings.CutSuffix(pattern, "*"); starred {
		return strings.HasPrefix(name, start)
	}
	return pattern == name
}
