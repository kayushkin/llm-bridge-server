package peoplematching

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

// unit is a normalized two-number embedding at an angle, so similarities are
// easy to reason about: cos(angle difference).
func unit(id, photoID string, degrees float64) Face {
	radians := degrees * math.Pi / 180
	return Face{ID: id, PhotoID: photoID, Embedding: []float32{float32(math.Cos(radians)), float32(math.Sin(radians))}}
}

func TestAFaceIsConfirmedOnlyWhenTheContextAgrees(t *testing.T) {
	references := map[string][]Face{
		"person_000001": {unit("face_1", "photo_1", 0), unit("face_2", "photo_2", 5)},
		"person_000002": {unit("face_3", "photo_3", 90)},
	}
	face := unit("face_9", "photo_9", 10)
	scores := ScorePeople(face, references)
	if scores[0].PersonID != "person_000001" {
		t.Fatalf("best = %+v, want person_000001", scores[0])
	}
	if verdict := Decide(scores, Around{Named: map[string]bool{"person_000001": true}}); verdict.Status != "confirmed" {
		t.Errorf("a close face named by the context = %+v, want confirmed", verdict)
	}
	if verdict := Decide(scores, Around{}); verdict.Status != "suggested" {
		t.Errorf("a close face with no context = %+v, want only suggested", verdict)
	}
	if verdict := Decide(ScorePeople(unit("face_8", "photo_8", 225), references), Around{Named: map[string]bool{"person_000001": true}}); verdict.Status != "" {
		t.Errorf("a face far from everyone = %+v, want nothing", verdict)
	}
}

func TestBeingThereCountsLikeTheContextAndLowersTheBarForASuggestion(t *testing.T) {
	references := map[string][]Face{"person_000001": {unit("face_1", "photo_1", 0)}}
	there := Around{Present: map[string]bool{"person_000001": true}}
	if verdict := Decide(ScorePeople(unit("face_9", "photo_9", 50), references), there); verdict.Status != "confirmed" || !verdict.Present {
		t.Errorf("a close face of someone who was there = %+v, want confirmed", verdict)
	}
	// 68 degrees is a similarity of 0.37: too far to suggest on its own.
	weak := ScorePeople(unit("face_8", "photo_8", 68), references)
	if verdict := Decide(weak, there); verdict.Status != "suggested" {
		t.Errorf("a weak match with someone who was there = %+v, want suggested", verdict)
	}
	if verdict := Decide(weak, Around{Named: map[string]bool{"person_000001": true}}); verdict.Status != "" {
		t.Errorf("a weak match the chat alone names = %+v, want nothing", verdict)
	}
}

func TestTwoPeopleTooAlikeAreOnlySuggested(t *testing.T) {
	references := map[string][]Face{
		"person_000001": {unit("face_1", "photo_1", 0)},
		"person_000002": {unit("face_2", "photo_2", 4)},
	}
	verdict := Decide(ScorePeople(unit("face_9", "photo_9", 2), references), Around{Named: map[string]bool{"person_000001": true, "person_000002": true}})
	if verdict.Status != "" {
		t.Errorf("a face as close to two people = %+v, want nothing: neither leads by the margin", verdict)
	}
}

func TestTheFaceThatRecursAcrossAChatIsItsCluster(t *testing.T) {
	faces := []Face{
		unit("face_1", "photo_1", 0), unit("face_2", "photo_1", 120),
		unit("face_3", "photo_2", 4), unit("face_4", "photo_3", 6),
		unit("face_5", "photo_4", 200), unit("face_6", "photo_4", 2),
	}
	cluster := ClusterInContext(faces)
	if len(cluster) != 4 {
		t.Fatalf("cluster = %v, want the four faces near 0 degrees, one per photo", cluster)
	}
	if ClusterInContext(faces[:3]) != nil {
		t.Error("a face on only two photos was answered as a cluster")
	}
}

func TestSeedFacesPicksThePersonOnEachPhoto(t *testing.T) {
	seeds := SeedFaces(map[string][]Face{
		"photo_1": {unit("face_1", "photo_1", 0), unit("face_2", "photo_1", 100)},
		"photo_2": {unit("face_3", "photo_2", 170), unit("face_4", "photo_2", 3)},
		"photo_3": {unit("face_5", "photo_3", 5)},
	})
	var ids []string
	for _, seed := range seeds {
		ids = append(ids, seed.ID)
	}
	if len(ids) != 3 || ids[0] != "face_1" || ids[1] != "face_4" || ids[2] != "face_5" {
		t.Errorf("seeds = %v, want face_1, face_4, face_5", ids)
	}
}

func TestACoveredFaceDoesNotShowItsOwner(t *testing.T) {
	// Twelve ordinary faces on twelve days, and a helmet worn on one day.
	faces := []Face{}
	for day := range 12 {
		faces = append(faces, unit(fmt.Sprintf("face_%d", day), fmt.Sprintf("photo_%d", day), float64(day)))
	}
	helmets := []Face{unit("helmet_1", "ride_1", 95), unit("helmet_2", "ride_2", 95), unit("helmet_3", "ride_3", 96), unit("helmet_4", "ride_4", 96)}
	sameOccasion := func(photoID, otherPhotoID string) bool {
		return strings.HasPrefix(photoID, "ride_") && strings.HasPrefix(otherPhotoID, "ride_")
	}
	kept := FacesThatShowTheirOwner(append(append([]Face{}, faces...), helmets...), sameOccasion)
	if len(kept) != len(faces) {
		t.Errorf("kept %d faces, want the %d ordinary ones: helmets of one day vouch only for each other", len(kept), len(faces))
	}
	// With nine other faces there is too little to judge the helmets by.
	few := append(append([]Face{}, faces[:9]...), helmets...)
	if kept := FacesThatShowTheirOwner(few, sameOccasion); len(kept) != len(few) {
		t.Errorf("kept %d of %d faces of someone with few faces, want them all", len(kept), len(few))
	}
}
