package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"runtime"
	"slices"
	"sync"
)

// archivedChunk and archive are what ui/bridge-ui/src/viewerKit/archive.ts reads,
// which says why the files are stored this way.
type archivedChunk struct {
	Data   []byte `json:"data"` // encoding/json writes base64
	Gzip   bool   `json:"gzip,omitempty"`
	Stride int    `json:"stride,omitempty"`
	Delta  bool   `json:"delta,omitempty"`
}

type archivedFile struct {
	Size   int   `json:"size"`
	Chunks []int `json:"chunks"`
}

type archive struct {
	Chunks []archivedChunk         `json:"chunks"`
	Files  map[string]archivedFile `json:"files"`
}

// piece is a run of a file's bytes. A stride above 1 means the run is rows of
// that many bytes.
type piece struct {
	bytes  []byte
	stride int
}

// buildArchive stores each distinct piece of the files once.
func buildArchive(files map[string][]byte) (*archive, error) {
	built := &archive{Files: map[string]archivedFile{}, Chunks: []archivedChunk{}}
	numbers := map[[sha256.Size]byte]int{}
	var pieces []piece
	for _, name := range sortedKeys(files) {
		contents := files[name]
		file := archivedFile{Size: len(contents), Chunks: []int{}}
		for _, part := range piecesOf(contents) {
			sum := sha256.Sum256(part.bytes)
			number, stored := numbers[sum]
			if !stored {
				number = len(pieces)
				numbers[sum] = number
				pieces = append(pieces, part)
			}
			file.Chunks = append(file.Chunks, number)
		}
		built.Files[name] = file
	}
	built.Chunks = make([]archivedChunk, len(pieces))
	failures := make([]error, len(pieces))
	var wait sync.WaitGroup
	slots := make(chan struct{}, runtime.GOMAXPROCS(0))
	for index := range pieces {
		wait.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wait.Done() }()
			built.Chunks[index], failures[index] = smallestChunk(pieces[index])
		}()
	}
	wait.Wait()
	for _, err := range failures {
		if err != nil {
			return nil, err
		}
	}
	return built, nil
}

// piecesOf cuts a .glb at the edges of its buffer views; any other file is one piece.
func piecesOf(contents []byte) []piece {
	read, err := readModel(contents)
	if err != nil || read.binaryStart == 0 {
		return []piece{{bytes: contents, stride: 1}}
	}
	strides := map[int]int{}
	cuts := []int{0, len(contents)}
	for index, view := range read.document.BufferViews {
		start := read.binaryStart + view.ByteOffset
		end := start + view.ByteLength
		if view.Buffer != 0 || start < 0 || end > len(contents) || end <= start {
			continue
		}
		cuts = append(cuts, start, end)
		strides[start] = read.strideOf(index)
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)
	pieces := make([]piece, 0, len(cuts))
	for index := 0; index+1 < len(cuts); index++ {
		part := piece{bytes: contents[cuts[index]:cuts[index+1]], stride: max(1, strides[cuts[index]])}
		if len(part.bytes)%part.stride != 0 {
			part.stride = 1
		}
		pieces = append(pieces, part)
	}
	return pieces
}

// strideOf is the bytes from one row of a buffer view to the next; 1 when it holds
// no rows, as a picture does not.
func (read *model) strideOf(view int) int {
	if stride := read.document.BufferViews[view].ByteStride; stride > 0 {
		return stride
	}
	componentBytes := map[int]int{5120: 1, 5121: 1, 5122: 2, 5123: 2, 5125: 4, 5126: 4}
	components := map[string]int{"SCALAR": 1, "VEC2": 2, "VEC3": 3, "VEC4": 4, "MAT2": 4, "MAT3": 9, "MAT4": 16}
	for _, accessor := range read.document.Accessors {
		if accessor.BufferView != nil && *accessor.BufferView == view {
			return max(1, componentBytes[accessor.ComponentType]*components[accessor.Type])
		}
	}
	return 1
}

func compressed(contents []byte) ([]byte, error) {
	var out bytes.Buffer
	writer, err := gzip.NewWriterLevel(&out, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(contents); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// splitRows puts the first byte of every row first, then every second byte, and
// so on; delta stores each as its difference from the row before.
func splitRows(rows []byte, stride int, delta bool) []byte {
	count := len(rows) / stride
	split := make([]byte, len(rows))
	for position := range stride {
		previous := byte(0)
		for row := range count {
			value := rows[row*stride+position]
			if delta {
				split[position*count+row] = value - previous
				previous = value
			} else {
				split[position*count+row] = value
			}
		}
	}
	return split
}

// smallestChunk packs a piece each way it can be read back and keeps the smallest.
func smallestChunk(part piece) (archivedChunk, error) {
	best := archivedChunk{Data: part.bytes}
	try := func(contents []byte, candidate archivedChunk) error {
		packed, err := compressed(contents)
		if err != nil {
			return err
		}
		if len(packed) < len(best.Data) {
			candidate.Data = packed
			candidate.Gzip = true
			best = candidate
		}
		return nil
	}
	if err := try(part.bytes, archivedChunk{}); err != nil {
		return best, err
	}
	if part.stride > 1 {
		for _, delta := range []bool{false, true} {
			if err := try(splitRows(part.bytes, part.stride, delta), archivedChunk{Stride: part.stride, Delta: delta}); err != nil {
				return best, err
			}
		}
	}
	return best, nil
}
