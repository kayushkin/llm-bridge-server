// Package peoplematching decides who is in a photo from three kinds of
// evidence: how close a face is to the faces already confirmed as a person,
// who the photo's context names (the chat it was sent in, the transcript that
// cites it), and who was confirmed on other photos of the same occasion. It
// decides only; reading the stores and writing the links is the command's
// job.
package peoplematching

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
)

// Thresholds on the cosine similarity of two normalized face embeddings
// (InsightFace buffalo_l). Faces of one person usually score above 0.5 and
// faces of two people below 0.3.
const (
	// ConfirmSimilarity is how close a face must be to a person's confirmed
	// faces to be confirmed, and only when the context names them or they were
	// there.
	ConfirmSimilarity = 0.5
	// SuggestSimilarity is how close a face must be to be suggested.
	SuggestSimilarity = 0.42
	// SuggestSimilarityWhenPresent is how close a face must be to be suggested
	// as someone confirmed on other photos of the same occasion. Measured on
	// 2026-12-28: from 0.35 to 0.42, 14 of 3,812 faces a person had marked as
	// nobody they know came this close to someone who was there, and 146 of
	// 3,505 undecided ones did, so about nine in ten such faces are that
	// person; under 0.35 strangers are a third of them.
	SuggestSimilarityWhenPresent = 0.35
	// ClusterSimilarity is how close two faces must be to count as the same
	// person when gathering a person's faces from their chats.
	ClusterSimilarity = 0.5
	// MinimumMargin is how far the best person must lead the next one.
	MinimumMargin = 0.08
	// LikenessToOwner is how close a confirmed face must be to its person's
	// faces from other occasions to help find them. Measured on 2026-12-28:
	// a face in a riding helmet and goggles came no closer than 0.18 to its
	// owner's others, and drawings, a motorbike and a man behind a camera
	// matched it above 0.42; masked faces and childhood photos of the same
	// person came to 0.27 and more.
	LikenessToOwner = 0.25
	// FacesToCompareWithOwner is how many faces from other occasions a person
	// needs before one of theirs is judged against them.
	FacesToCompareWithOwner = 10
	// ClusterMinimumPhotos is how many of a person's chat photos must share a
	// face before it is suggested as theirs.
	ClusterMinimumPhotos = 3
)

// Face is a face with its normalized embedding.
type Face struct {
	ID        string
	PhotoID   string
	Embedding []float32
}

// DecodeEmbedding reads photo-store's base64 little-endian float32s.
func DecodeEmbedding(encoded string) ([]float32, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw)%4 != 0 || len(raw) == 0 {
		return nil, fmt.Errorf("not a float32 embedding")
	}
	values := make([]float32, len(raw)/4)
	for index := range values {
		values[index] = math.Float32frombits(binary.LittleEndian.Uint32(raw[index*4:]))
	}
	return values, nil
}

// Similarity is the cosine similarity of two normalized embeddings.
func Similarity(a, b []float32) float64 {
	// Four sums at once: a run compares hundreds of millions of values.
	var first, second, third, fourth float64
	b = b[:len(a)]
	index := 0
	for ; index+4 <= len(a); index += 4 {
		first += float64(a[index]) * float64(b[index])
		second += float64(a[index+1]) * float64(b[index+1])
		third += float64(a[index+2]) * float64(b[index+2])
		fourth += float64(a[index+3]) * float64(b[index+3])
	}
	for ; index < len(a); index++ {
		first += float64(a[index]) * float64(b[index])
	}
	return first + second + third + fourth
}

// PersonScore is how close a face is to one person's confirmed faces: the
// mean of its three closest, or fewer when fewer are known.
type PersonScore struct {
	PersonID   string
	Similarity float64
	References int
}

// ScorePeople scores a face against every person with confirmed faces, best
// first. A reference that is this very face is skipped.
func ScorePeople(face Face, references map[string][]Face) []PersonScore {
	scores := []PersonScore{}
	for personID, faces := range references {
		closest := [3]float64{math.Inf(-1), math.Inf(-1), math.Inf(-1)}
		compared := 0
		for _, reference := range faces {
			if reference.ID == face.ID {
				continue
			}
			compared++
			similarity := Similarity(face.Embedding, reference.Embedding)
			for place := range closest {
				if similarity > closest[place] {
					copy(closest[place+1:], closest[place:])
					closest[place] = similarity
					break
				}
			}
		}
		if compared == 0 {
			continue
		}
		top := closest[:min(3, compared)]
		var sum float64
		for _, value := range top {
			sum += value
		}
		scores = append(scores, PersonScore{PersonID: personID, Similarity: sum / float64(len(top)), References: len(faces)})
	}
	sort.Slice(scores, func(i, j int) bool { return scores[i].Similarity > scores[j].Similarity })
	return scores
}

// FacesThatShowTheirOwner leaves out of a person's confirmed faces the ones
// too covered to look like anyone: a helmet or a mask matches other helmets
// and masks, whoever wears them. A face stays when three of the person's
// faces from other occasions are like it, and when the person has too few of
// those to judge by. sameOccasion says whether two photos were taken on one
// occasion, where the same helmet would vouch for itself.
func FacesThatShowTheirOwner(faces []Face, sameOccasion func(photoID, otherPhotoID string) bool) []Face {
	kept := make([]Face, 0, len(faces))
	for _, face := range faces {
		compared, alike := 0, 0
		for _, other := range faces {
			if other.PhotoID == face.PhotoID || sameOccasion(face.PhotoID, other.PhotoID) {
				continue
			}
			compared++
			if Similarity(face.Embedding, other.Embedding) >= LikenessToOwner {
				alike++
			}
			if alike == 3 {
				break
			}
		}
		if alike == 3 || compared < FacesToCompareWithOwner {
			kept = append(kept, face)
		}
	}
	return kept
}

// Verdict is what to propose for one face.
type Verdict struct {
	PersonID   string
	Status     string // "confirmed", "suggested" or "" for nothing
	Similarity float64
	InContext  bool
	// Present says the person is confirmed on other photos of the occasion.
	Present bool
}

// Around is what a photo's surroundings say about who may be in it.
type Around struct {
	// Named are the people its chat or transcript names.
	Named map[string]bool
	// Present are the people confirmed on other photos of the same occasion.
	Present map[string]bool
}

// Decide turns a face's scores and what is around its photo into a verdict:
// confirmed when the face is close to a person's confirmed faces, clearly
// closer than to anyone else, and the context names that person or they were
// there; suggested when it is close enough to be worth a look, which takes
// less for someone who was there; otherwise nothing.
func Decide(scores []PersonScore, around Around) Verdict {
	if len(scores) == 0 {
		return Verdict{}
	}
	best := scores[0]
	margin := best.Similarity
	if len(scores) > 1 {
		margin = best.Similarity - scores[1].Similarity
	}
	verdict := Verdict{PersonID: best.PersonID, Similarity: best.Similarity,
		InContext: around.Named[best.PersonID], Present: around.Present[best.PersonID]}
	switch {
	case margin < MinimumMargin:
	case best.Similarity >= ConfirmSimilarity && (verdict.InContext || verdict.Present):
		verdict.Status = "confirmed"
	case best.Similarity >= SuggestSimilarity, best.Similarity >= SuggestSimilarityWhenPresent && verdict.Present:
		verdict.Status = "suggested"
	}
	return verdict
}

// ClusterInContext finds the face that recurs most across a person's chat
// photos — in a one-to-one chat, the face that is not the operator's is
// most often the other person's. It answers that face and its look-alikes,
// at most one per photo, or nothing when no face recurs on at least
// ClusterMinimumPhotos photos.
func ClusterInContext(faces []Face) []Face {
	var bestCluster []Face
	for _, center := range faces {
		closestPerPhoto := map[string]Face{}
		closestSimilarity := map[string]float64{}
		for _, other := range faces {
			similarity := 1.0
			if other.ID != center.ID {
				similarity = Similarity(center.Embedding, other.Embedding)
			}
			if similarity < ClusterSimilarity {
				continue
			}
			if previous, seen := closestSimilarity[other.PhotoID]; !seen || similarity > previous {
				closestSimilarity[other.PhotoID] = similarity
				closestPerPhoto[other.PhotoID] = other
			}
		}
		if len(closestPerPhoto) > len(bestCluster) {
			bestCluster = bestCluster[:0]
			for _, face := range closestPerPhoto {
				bestCluster = append(bestCluster, face)
			}
		}
	}
	if len(bestCluster) < ClusterMinimumPhotos {
		return nil
	}
	sort.Slice(bestCluster, func(i, j int) bool { return bestCluster[i].ID < bestCluster[j].ID })
	return bestCluster
}

// SeedFaces picks, from photos a person confirmed they are in, the face on
// each that is them: the face most like the faces on the other photos.
func SeedFaces(facesByPhoto map[string][]Face) []Face {
	var seeds []Face
	for photoID, faces := range facesByPhoto {
		var best Face
		bestScore := math.Inf(-1)
		for _, face := range faces {
			var score float64
			for otherPhotoID, others := range facesByPhoto {
				if otherPhotoID == photoID {
					continue
				}
				closest := math.Inf(-1)
				for _, other := range others {
					closest = math.Max(closest, Similarity(face.Embedding, other.Embedding))
				}
				if !math.IsInf(closest, -1) {
					score += closest
				}
			}
			if score > bestScore {
				best, bestScore = face, score
			}
		}
		if best.ID != "" {
			seeds = append(seeds, best)
		}
	}
	sort.Slice(seeds, func(i, j int) bool { return seeds[i].ID < seeds[j].ID })
	return seeds
}
