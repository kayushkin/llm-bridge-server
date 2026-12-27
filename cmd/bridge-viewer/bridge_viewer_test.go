package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/ui"
)

// triangleModel is a .glb of one triangle for each named part, all sharing one block
// of positions.
func triangleModel(t *testing.T, partNames ...string) []byte {
	t.Helper()
	var positions bytes.Buffer
	for _, corner := range []float32{0, 0, 0, 1, 0, 0, 0, 2, 0} {
		if err := binary.Write(&positions, binary.LittleEndian, math.Float32bits(corner)); err != nil {
			t.Fatal(err)
		}
	}
	nodes, scene := []map[string]any{}, []int{}
	for index, name := range partNames {
		nodes = append(nodes, map[string]any{"name": name, "mesh": 0})
		scene = append(scene, index)
	}
	document, err := json.Marshal(map[string]any{
		"asset": map[string]any{"version": "2.0"}, "scene": 0, "scenes": []any{map[string]any{"nodes": scene}}, "nodes": nodes,
		"meshes":      []any{map[string]any{"name": "Triangle", "primitives": []any{map[string]any{"attributes": map[string]int{"POSITION": 0}, "material": 0}}}},
		"materials":   []any{map[string]any{"name": "Paint", "doubleSided": true}},
		"accessors":   []any{map[string]any{"bufferView": 0, "componentType": 5126, "type": "VEC3", "count": 3, "min": []int{0, 0, 0}, "max": []int{1, 2, 0}}},
		"bufferViews": []any{map[string]any{"buffer": 0, "byteOffset": 0, "byteLength": positions.Len()}},
		"buffers":     []any{map[string]any{"byteLength": positions.Len()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for len(document)%4 != 0 {
		document = append(document, ' ')
	}
	var file bytes.Buffer
	for _, value := range []uint32{glbMagic, 2, uint32(12 + 8 + len(document) + 8 + positions.Len()), uint32(len(document)), glbJSONChunk} {
		file.Write(binary.LittleEndian.AppendUint32(nil, value))
	}
	file.Write(document)
	file.Write(binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, uint32(positions.Len())), glbBinaryChunk))
	file.Write(positions.Bytes())
	return file.Bytes()
}

func writeFile(t *testing.T, folder, name string, contents []byte) string {
	t.Helper()
	path := filepath.Join(folder, name)
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func picture(t *testing.T) []byte {
	t.Helper()
	var written bytes.Buffer
	if err := png.Encode(&written, image.NewGray(image.Rect(0, 0, 40, 60))); err != nil {
		t.Fatal(err)
	}
	return written.Bytes()
}

// restore does what readArchivedFile in archive.ts does.
func restore(t *testing.T, packed *archive, name string) []byte {
	t.Helper()
	var contents []byte
	for _, number := range packed.Files[name].Chunks {
		chunk := packed.Chunks[number]
		stored := chunk.Data
		if chunk.Gzip {
			reader, err := gzip.NewReader(bytes.NewReader(stored))
			if err != nil {
				t.Fatal(err)
			}
			if stored, err = io.ReadAll(reader); err != nil {
				t.Fatal(err)
			}
		}
		if chunk.Stride > 1 {
			count := len(stored) / chunk.Stride
			rows := make([]byte, len(stored))
			for position := range chunk.Stride {
				previous := byte(0)
				for row := range count {
					value := stored[position*count+row]
					if chunk.Delta {
						value += previous
						previous = value
					}
					rows[row*chunk.Stride+position] = value
				}
			}
			stored = rows
		}
		contents = append(contents, stored...)
	}
	return contents
}

func TestArchiveGivesBackEveryByteAndStoresSharedPiecesOnce(t *testing.T) {
	long := bytes.Repeat([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}, 400)
	for index := range long {
		long[index] += byte(index / 12)
	}
	for _, stride := range []int{1, 4, 12} {
		chunk, err := smallestChunk(piece{long, stride})
		if err != nil {
			t.Fatal(err)
		}
		packed := &archive{Chunks: []archivedChunk{chunk}, Files: map[string]archivedFile{"rows": {len(long), []int{0}}}}
		if !bytes.Equal(restore(t, packed, "rows"), long) {
			t.Errorf("stride %d does not come back as it went in", stride)
		}
	}
	files := map[string][]byte{"a.glb": triangleModel(t, "Hat"), "b.glb": triangleModel(t, "Hat", "Coat"), "c.png": picture(t)}
	packed, err := buildArchive(files)
	if err != nil {
		t.Fatal(err)
	}
	for name, contents := range files {
		if !bytes.Equal(restore(t, packed, name), contents) || packed.Files[name].Size != len(contents) {
			t.Errorf("%s does not come back as it went in", name)
		}
	}
	first, second := packed.Files["a.glb"].Chunks, packed.Files["b.glb"].Chunks
	if first[len(first)-1] != second[len(second)-1] {
		t.Error("the positions the two models share are stored twice")
	}
}

func TestDescriptionFaultsAreAllReported(t *testing.T) {
	folder := t.TempDir()
	writeFile(t, folder, "lamp.glb", triangleModel(t, "Post", "Glass front"))
	writeFile(t, folder, "lamp.png", picture(t))
	faults := map[string]string{
		`{"title":"Lamp","subjects":[{"name":"Lamp","versions":[{"name":"A","model":"lamp.glb"}]}],"feature":{}}`: `unknown field "feature"`,
		`{"subjects":[]}`: "title is missing",
		`{"title":"Lamp","subjects":[{"name":"Lamp","versions":[{"name":"A","model":"none.glb"}]}]}`:                                                                         "none.glb",
		`{"title":"Lamp","subjects":[{"name":"Lamp","versions":[{"name":"A","model":"lamp.png"}]}]}`:                                                                         "not a .glb",
		`{"title":"Lamp","subjects":[{"name":"Lamp","versions":[{"name":"A","picture":"lamp.glb"}]}]}`:                                                                       "not a picture",
		`{"title":"Lamp","subjects":[{"name":"Lamp","versions":[{"name":"A"},{"name":"A","model":"lamp.glb"}]}]}`:                                                            `two versions named "A"`,
		`{"title":"Lamp","subjects":[{"name":"Lamp","versions":[{"name":"A","model":"lamp.glb"}]}],"features":{"note":false}}`:                                               `no feature is named "note"`,
		`{"title":"Lamp","subjects":[{"name":"Lamp","versions":[{"name":"A","model":"lamp.glb"}]}],"parts":{"Shade":["Shade*"]}}`:                                            `no part is named "Shade*"`,
		`{"title":"Lamp","subjects":[{"name":"Lamp","versions":[{"name":"A","picture":"lamp.png","crops":{"Side":[0,0,9,9]}}]}]}`:                                            `crops for view "Side"`,
		`{"title":"Lamp","subjects":[{"name":"Lamp","versions":[{"name":"A","picture":"lamp.png","crops":{"Front":[0,0,9]}}]}]}`:                                             "x, y, width, height",
		`{"title":"Lamp","subjects":[{"name":"Lamp","versions":[{"name":"A","model":"lamp.glb"}]}],"start":{"look":"claylike"}}`:                                             "start.look",
		`{"title":"Lamp","subjects":[{"name":"Lamp","versions":[{"name":"A","model":"lamp.glb"}]}],"start":{"clip":"Walk"}}`:                                                 "start.clip",
		`{"title":"Lamp","subjects":[{"name":"Lamp","versions":[{"name":"A","model":"lamp.glb"}]}],"views":[{"name":"Front, left"},{"name":"Top","target":[0,1],"size":0}]}`: "leave the comma out",
	}
	for description, wanted := range faults {
		_, err := readSource([]string{writeFile(t, folder, "viewer.json", []byte(description))}, "")
		if err == nil || !strings.Contains(err.Error(), wanted) {
			t.Errorf("%s\n  gave %v\n  and should have said %q", description, err, wanted)
		}
	}
	good := `{"title":"Lamp","subjects":[{"name":"Lamp","versions":[{"name":"Model","model":"lamp.glb"},{"name":"Art","picture":"lamp.png","crops":{"Front":[0,0,40,60]}}]}],
		"parts":{"Glass":["Glass*"]},"features":{"notes":false},"start":{"look":"clay","layout":"outline","view":"Above"}}`
	if _, err := readSource([]string{writeFile(t, folder, "viewer.json", []byte(good))}, ""); err != nil {
		t.Errorf("a good description is refused: %v", err)
	}
}

func TestBareFilesBecomeVersionsOfOneSubject(t *testing.T) {
	folder := t.TempDir()
	source, err := readSource([]string{writeFile(t, folder, "Lamp.glb", triangleModel(t, "Post")), writeFile(t, folder, "Drawing.png", picture(t))}, "Two lamps")
	if err != nil {
		t.Fatal(err)
	}
	versions := source.description.Subjects[0].Versions
	if source.description.Title != "Two lamps" || len(versions) != 2 || versions[0].Name != "Lamp" || versions[1].Picture == "" {
		t.Errorf("got %+v", source.description)
	}
}

func TestPartsAreNamedAsTheViewerNamesThem(t *testing.T) {
	read, err := readModel(triangleModel(t, "Post", ""))
	if err != nil {
		t.Fatal(err)
	}
	parts := read.parts()
	if parts[0].name != "Post" || parts[1].name != "Triangle" || parts[0].material != "Paint" || parts[0].triangles != 1 {
		t.Errorf("got %+v", parts)
	}
	read.document.Meshes[0].Primitives = append(read.document.Meshes[0].Primitives, read.document.Meshes[0].Primitives[0])
	read.document.Meshes[0].Primitives[1].Material = nil
	if parts = read.parts(); parts[0].name != "Post · Paint" || parts[1].name != "Post · 2" {
		t.Errorf("got %+v", parts)
	}
	contents := triangleModel(t, "Post")
	if _, err := readModel(contents[:len(contents)-4]); err == nil {
		t.Error("a file cut short is accepted")
	}
}

func TestFlagsMayFollowTheFileNames(t *testing.T) {
	flags := newFlags("build", "")
	output := flags.String("o", "", "")
	share := flags.Bool("share", false, "")
	names, err := parse(flags, []string{"a.glb", "-o", "page.html", "b.glb", "--share"})
	if err != nil || strings.Join(names, " ") != "a.glb b.glb" || *output != "page.html" || !*share {
		t.Errorf("got %v, %q, %v, %v", names, *output, *share, err)
	}
}

// TestBuiltPageOpensInChrome needs the page scripts/build-ui.sh builds and a Chrome,
// and has nothing to test without either.
func TestBuiltPageOpensInChrome(t *testing.T) {
	if _, err := ui.ViewerPage(); err != nil {
		t.Skip(err)
	}
	if _, err := findChrome(); errors.Is(err, errNoChrome) {
		t.Skip(err)
	}
	folder := t.TempDir()
	writeFile(t, folder, "lamp.glb", triangleModel(t, "Post", "Glass </script> front"))
	writeFile(t, folder, "lamp.png", picture(t))
	writeFile(t, folder, "extra.js", []byte("viewer.addButton({ label: 'Extra', onPress() {} }); viewer.onModel((model) => { document.title = model.parts.map((part) => part.name).join('|') })"))
	description := `{"title":"Lamp <1>","script":"extra.js","subjects":[{"name":"Lamp","versions":[{"name":"Model","model":"lamp.glb"},{"name":"Art","picture":"lamp.png"}]}]}`
	source, err := readSource([]string{writeFile(t, folder, "viewer.json", []byte(description))}, "")
	if err != nil {
		t.Fatal(err)
	}
	contents, err := buildPage(source)
	if err != nil {
		t.Fatal(err)
	}
	path := writeFile(t, folder, "lamp.html", contents)
	ctx, cancel := chromeContext()
	defer cancel()
	if err := checkPage(ctx, path, filepath.Join(folder, "lamp.check.png")); err != nil {
		t.Fatal(err)
	}
	written, err := takePictures(ctx, path, pictureRequest{views: []string{"Front", "above"}, separate: true, width: 300, height: 200, folder: filepath.Join(folder, "stills")})
	if err != nil || len(written) != 3 {
		t.Errorf("got %v, %v", written, err)
	}
	if _, err := takePictures(ctx, path, pictureRequest{views: []string{"Sideways"}, width: 300, height: 200, folder: folder}); err == nil || !strings.Contains(err.Error(), `no view is named "Sideways"`) {
		t.Errorf("an unknown view gave %v", err)
	}
	page, err := openViewerPage(ctx, path, 600, 500)
	if err != nil {
		t.Fatal(err)
	}
	defer page.close()
	var title string
	if err := page.evaluate(ctx, "document.title", &title); err != nil || title != "Post|Glass </script> front" {
		t.Errorf("the page's own script saw parts %q (%v)", title, err)
	}
}

func TestPageThatDoesNotOpenIsReported(t *testing.T) {
	if _, err := findChrome(); errors.Is(err, errNoChrome) {
		t.Skip(err)
	}
	path := writeFile(t, t.TempDir(), "broken.html", []byte("<script>throw new Error('nothing here')</script>"))
	ctx, cancel := context.WithTimeout(t.Context(), chromeTime)
	defer cancel()
	if _, err := openViewerPage(ctx, path, 600, 500); err == nil || !strings.Contains(err.Error(), "nothing here") {
		t.Errorf("got %v", err)
	}
}
