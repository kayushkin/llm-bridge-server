package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// model is a .glb read far enough to name what is in it and to find where each
// block of its data starts.
type model struct {
	document gltfDocument
	// binaryStart is where the binary chunk's data starts in the file; 0 for none.
	binaryStart int
	fileBytes   int
}

type gltfDocument struct {
	Nodes []struct {
		Name string `json:"name"`
		Mesh *int   `json:"mesh"`
		Skin *int   `json:"skin"`
	} `json:"nodes"`
	Meshes []struct {
		Name       string `json:"name"`
		Primitives []struct {
			Attributes map[string]int `json:"attributes"`
			Indices    *int           `json:"indices"`
			Material   *int           `json:"material"`
			Targets    []any          `json:"targets"`
		} `json:"primitives"`
		Extras struct {
			TargetNames []string `json:"targetNames"`
		} `json:"extras"`
	} `json:"meshes"`
	Materials []struct {
		Name string `json:"name"`
	} `json:"materials"`
	Skins []struct {
		Joints []int `json:"joints"`
	} `json:"skins"`
	Animations []struct {
		Name     string `json:"name"`
		Samplers []struct {
			Input int `json:"input"`
		} `json:"samplers"`
	} `json:"animations"`
	Accessors []struct {
		BufferView    *int      `json:"bufferView"`
		ComponentType int       `json:"componentType"`
		Type          string    `json:"type"`
		Count         int       `json:"count"`
		Max           []float64 `json:"max"`
	} `json:"accessors"`
	BufferViews []struct {
		Buffer     int `json:"buffer"`
		ByteOffset int `json:"byteOffset"`
		ByteLength int `json:"byteLength"`
		ByteStride int `json:"byteStride"`
	} `json:"bufferViews"`
	Buffers []struct {
		URI string `json:"uri"`
	} `json:"buffers"`
	Images []struct {
		URI string `json:"uri"`
	} `json:"images"`
	ExtensionsRequired []string `json:"extensionsRequired"`
}

const (
	glbMagic       = 0x46546C67
	glbJSONChunk   = 0x4E4F534A
	glbBinaryChunk = 0x004E4942
)

func readModel(contents []byte) (*model, error) {
	if len(contents) < 20 || binary.LittleEndian.Uint32(contents) != glbMagic {
		return nil, errors.New("this is not a .glb file")
	}
	if length := int(binary.LittleEndian.Uint32(contents[8:])); length != len(contents) {
		return nil, fmt.Errorf("the file says it is %d bytes long and is %d: it was cut short or changed", length, len(contents))
	}
	read := &model{fileBytes: len(contents)}
	for at := 12; at < len(contents); {
		if at+8 > len(contents) {
			return nil, errors.New("the file ends inside a chunk heading")
		}
		length := int(binary.LittleEndian.Uint32(contents[at:]))
		kind := binary.LittleEndian.Uint32(contents[at+4:])
		start := at + 8
		if start+length > len(contents) {
			return nil, errors.New("the file ends inside a chunk")
		}
		switch kind {
		case glbJSONChunk:
			if err := json.Unmarshal(contents[start:start+length], &read.document); err != nil {
				return nil, fmt.Errorf("its JSON does not parse: %w", err)
			}
		case glbBinaryChunk:
			read.binaryStart = start
		}
		at = start + length
	}
	for _, buffer := range read.document.Buffers {
		if buffer.URI != "" && !strings.HasPrefix(buffer.URI, "data:") {
			return nil, fmt.Errorf("it keeps its data in another file (%s); export it as one .glb", buffer.URI)
		}
	}
	for _, image := range read.document.Images {
		if image.URI != "" && !strings.HasPrefix(image.URI, "data:") {
			return nil, fmt.Errorf("it keeps a texture in another file (%s); export it as one .glb", image.URI)
		}
	}
	for _, extension := range read.document.ExtensionsRequired {
		if extension == "KHR_draco_mesh_compression" || extension == "KHR_texture_basisu" {
			return nil, fmt.Errorf("it needs %s, which the viewer cannot read; export it without that compression", extension)
		}
	}
	return read, nil
}

type modelPart struct {
	name      string
	triangles int
	material  string
	skinned   bool
}

// parts names each part as the viewer does (partName in
// ui/bridge-ui/src/viewerKit/modelStage.ts).
func (read *model) parts() []modelPart {
	var parts []modelPart
	document := read.document
	for _, node := range document.Nodes {
		if node.Mesh == nil || *node.Mesh >= len(document.Meshes) {
			continue
		}
		mesh := document.Meshes[*node.Mesh]
		for index, primitive := range mesh.Primitives {
			material := ""
			if primitive.Material != nil && *primitive.Material < len(document.Materials) {
				material = document.Materials[*primitive.Material].Name
			}
			name := node.Name
			if name == "" {
				name = mesh.Name
			}
			if len(mesh.Primitives) == 1 {
				if name == "" {
					name = fmt.Sprintf("Part %d", len(parts)+1)
				}
			} else {
				if name == "" {
					name = "Part"
				}
				if material == "" {
					name = fmt.Sprintf("%s · %d", name, index+1)
				} else {
					name += " · " + material
				}
			}
			corners := 0
			if primitive.Indices != nil && *primitive.Indices < len(document.Accessors) {
				corners = document.Accessors[*primitive.Indices].Count
			} else if position, has := primitive.Attributes["POSITION"]; has && position < len(document.Accessors) {
				corners = document.Accessors[position].Count
			}
			parts = append(parts, modelPart{name: name, triangles: corners / 3, material: material, skinned: node.Skin != nil})
		}
	}
	return parts
}

func (read *model) clipNames() []string {
	names := make([]string, len(read.document.Animations))
	for index, animation := range read.document.Animations {
		names[index] = animation.Name
		if names[index] == "" {
			names[index] = fmt.Sprintf("Clip %d", index+1)
		}
	}
	return names
}

func (read *model) clipSeconds(index int) float64 {
	longest := 0.0
	for _, sampler := range read.document.Animations[index].Samplers {
		if sampler.Input < len(read.document.Accessors) {
			if most := read.document.Accessors[sampler.Input].Max; len(most) == 1 {
				longest = max(longest, most[0])
			}
		}
	}
	return longest
}

func (read *model) shapeNames() []string {
	names := map[string]bool{}
	for _, mesh := range read.document.Meshes {
		for _, name := range mesh.Extras.TargetNames {
			names[name] = true
		}
	}
	return sortedKeys(names)
}

func (read *model) boneNames() []string {
	names := map[string]bool{}
	for _, skin := range read.document.Skins {
		for _, joint := range skin.Joints {
			if joint < len(read.document.Nodes) {
				names[read.document.Nodes[joint].Name] = true
			}
		}
	}
	return sortedKeys(names)
}

// writeModelReport prints the names a description can use.
func writeModelReport(out io.Writer, path string, read *model) {
	parts := read.parts()
	triangles := 0
	for _, part := range parts {
		triangles += part.triangles
	}
	fmt.Fprintf(out, "%s: %.1f MB, %d triangles\n", path, float64(read.fileBytes)/(1<<20), triangles)
	fmt.Fprintf(out, "  parts (%d):\n", len(parts))
	sort.SliceStable(parts, func(i, j int) bool { return parts[i].triangles > parts[j].triangles })
	for _, part := range parts {
		fmt.Fprintf(out, "    %-36s %7d triangles  %s\n", part.name, part.triangles, part.material)
	}
	clips := read.clipNames()
	for index := range clips {
		clips[index] = fmt.Sprintf("%s (%.2f s)", clips[index], read.clipSeconds(index))
	}
	for _, list := range []struct {
		name   string
		values []string
	}{{"clips", clips}, {"shapes", read.shapeNames()}, {"bones", read.boneNames()}} {
		if len(list.values) > 0 {
			fmt.Fprintf(out, "  %s (%d): %s\n", list.name, len(list.values), strings.Join(list.values, ", "))
		}
	}
}
