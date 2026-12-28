package facepasses

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/peoplematching"
)

// checkerWith is a photo checker holding the faces and links given, with no
// store behind it: enough for the decisions.
func checkerWith(t *testing.T, faces []photos.Face, links []photos.PhotoPerson) *photoChecker {
	t.Helper()
	checker := &photoChecker{photos: map[string]photos.Photo{}, faces: map[string]photos.Face{}, embeddings: map[string][]float32{},
		facesOfPhoto: map[string][]photos.Face{}, linksOfPhoto: map[string][]photos.PhotoPerson{}, confirmedFaces: map[string][]string{}, strangers: map[string]bool{}}
	for _, each := range faces {
		embedding, err := peoplematching.DecodeEmbedding(each.EmbeddingFloat32Base64)
		if err != nil {
			t.Fatal(err)
		}
		checker.faces[each.ID], checker.embeddings[each.ID] = each, embedding
		checker.facesOfPhoto[each.PhotoID] = append(checker.facesOfPhoto[each.PhotoID], each)
	}
	for _, link := range links {
		checker.linksOfPhoto[link.PhotoID] = append(checker.linksOfPhoto[link.PhotoID], link)
		if link.Status == photos.PhotoPersonConfirmed && link.FaceID != "" {
			checker.confirmedFaces[link.PersonID] = append(checker.confirmedFaces[link.PersonID], link.FaceID)
		}
	}
	return checker
}

func TestSettleWritesOnlyWhatNothingContradicts(t *testing.T) {
	small := face("face_000014", "photo_000010", 5, 0)
	small.Box = photos.FaceBox{Left: 0.5, Top: 0.5, Right: 0.52, Bottom: 0.52}
	faces := []photos.Face{
		face("face_000001", "photo_000001", 0, 0), face("face_000002", "photo_000002", 0, 0.05),
		face("face_000010", "photo_000010", 0, 0.1), // like person_000001
		face("face_000011", "photo_000010", 4, 0),   // like nobody
		face("face_000012", "photo_000010", 0, 0.2), // confirmed as someone else
		face("face_000013", "photo_000010", 0, 0.3), // in a group of strangers
		small,
	}
	suggestion := photos.PhotoPerson{ID: "photo_person_000010", PhotoID: "photo_000010", PersonID: "person_000001", FaceID: "face_000010", Status: photos.PhotoPersonSuggested}
	checker := checkerWith(t, faces, []photos.PhotoPerson{
		{ID: "photo_person_000001", PhotoID: "photo_000001", PersonID: "person_000001", FaceID: "face_000001", Status: photos.PhotoPersonConfirmed},
		{ID: "photo_person_000002", PhotoID: "photo_000002", PersonID: "person_000001", FaceID: "face_000002", Status: photos.PhotoPersonConfirmed},
		{ID: "photo_person_000012", PhotoID: "photo_000010", PersonID: "person_000002", FaceID: "face_000012", Status: photos.PhotoPersonConfirmed},
		suggestion,
	})
	checker.strangers["face_000013"] = true
	q := photoQuestion{photoID: "photo_000010"}
	for index, each := range checker.facesOfPhoto["photo_000010"] {
		q.numbered = append(q.numbered, numberedFace{index + 1, each})
	}
	for name, test := range map[string]struct {
		answer             photoAnswer
		wantStatus, wantID string
		held               bool
	}{
		"sure, and the face agrees":            {photoAnswer{InPhoto: "yes", Face: 1, Confidence: 0.95}, photos.PhotoPersonConfirmed, "face_000010", false},
		"not sure enough":                      {photoAnswer{InPhoto: "yes", Face: 1, Confidence: 0.8}, "", "face_000010", false},
		"sure of a clear face unlike them":     {photoAnswer{InPhoto: "yes", Face: 2, Confidence: 0.95}, "", "face_000010", true},
		"sure of a face that is someone else":  {photoAnswer{InPhoto: "yes", Face: 3, Confidence: 0.95}, "", "face_000010", true},
		"sure of a face marked as nobody":      {photoAnswer{InPhoto: "yes", Face: 4, Confidence: 0.95}, "", "face_000010", true},
		"sure of a face too small to compare":  {photoAnswer{InPhoto: "yes", Face: 5, Confidence: 0.95}, photos.PhotoPersonConfirmed, "face_000014", false},
		"in the photo with their face unboxed": {photoAnswer{InPhoto: "yes", Face: 0, Confidence: 0.95}, photos.PhotoPersonConfirmed, "", false},
		"sure they are not there":              {photoAnswer{InPhoto: "no", Confidence: 0.95}, photos.PhotoPersonRejected, "face_000010", false},
		"not sure they are not there":          {photoAnswer{InPhoto: "no", Confidence: 0.6}, "", "face_000010", false},
		"cannot tell":                          {photoAnswer{InPhoto: "cannot_tell", Confidence: 0.99}, "", "face_000010", false},
	} {
		status, faceID, held := checker.settle(q, suggestion, test.answer, 0.85)
		if status != test.wantStatus || faceID != test.wantID || (held != "") != test.held {
			t.Errorf("%s: settled %q on %q, held %q; want %q on %q, held %t", name, status, faceID, held, test.wantStatus, test.wantID, test.held)
		}
	}
}

func TestUndecidedOnAsksOncePerLinkAndWaitsForAFirstConfirmedFace(t *testing.T) {
	checker := checkerWith(t, []photos.Face{face("face_000001", "photo_000001", 0, 0)}, []photos.PhotoPerson{
		{ID: "photo_person_000001", PhotoID: "photo_000001", PersonID: "person_000001", FaceID: "face_000001", Status: photos.PhotoPersonConfirmed},
		{ID: "photo_person_000002", PhotoID: "photo_000002", PersonID: "person_000001", Status: photos.PhotoPersonSuggested,
			Evidence: "Close. " + faceOnlyCheckMarker + " 3 faces confirmed as them and said unsure: too small."},
		{ID: "photo_person_000003", PhotoID: "photo_000002", PersonID: "person_000002", Status: photos.PhotoPersonSuggested},
		{ID: "photo_person_000004", PhotoID: "photo_000003", PersonID: "person_000001", Status: photos.PhotoPersonSuggested,
			Evidence: "Close. " + photoCheckMarker + " a model says it cannot tell: dark."},
	})
	undecided, waiting := checker.undecidedOn("photo_000002", false)
	if len(undecided) != 1 || undecided[0].ID != "photo_person_000002" || waiting != 1 {
		t.Fatalf("photo_000002 asks about %v with %d waiting; want the link the older check left unsure, and one waiting", undecided, waiting)
	}
	if undecided, _ := checker.undecidedOn("photo_000003", false); len(undecided) != 0 {
		t.Fatalf("a link already asked about is asked again: %v", undecided)
	}
	for decidedBy, want := range map[string]int{matcherName + ": a model says this is someone else": 1, "a person": 0, photoCheckerName + ": a model looked at the whole photo": 0} {
		checker.linksOfPhoto["photo_000004"] = []photos.PhotoPerson{{ID: "photo_person_000005", PhotoID: "photo_000004", PersonID: "person_000001",
			Status: photos.PhotoPersonRejected, DecidedBy: decidedBy}}
		if undecided, _ := checker.undecidedOn("photo_000004", true); len(undecided) != want {
			t.Errorf("a link rejected by %q is asked about %d times, want %d", decidedBy, len(undecided), want)
		}
	}
	if undecided, _ := checker.undecidedOn("photo_000003", true); len(undecided) != 1 {
		t.Fatal("asking again leaves out a link already asked about")
	}
}

func TestEvidenceKeepsWhyAndReplacesTheEarlierAnswer(t *testing.T) {
	earlier := "Face matches 3 confirmed photos of [them](ref:person_000001) (similarity 0.44). " + faceOnlyCheckMarker + " 3 faces confirmed as them and said unsure: too small."
	got := evidenceWith(earlier, "test-model", photoAnswer{InPhoto: "no", Confidence: 0.92, Reason: "Another nose."}, "")
	want := "Face matches 3 confirmed photos of [them](ref:person_000001) (similarity 0.44). Looking at the whole photo, test-model says they are not in it (92% sure): Another nose."
	if got != want {
		t.Fatalf("evidence = %q, want %q", got, want)
	}
	if reason := reasonForPrompt(got); reason != "Face matches 3 confirmed photos of them." {
		t.Fatalf("the prompt's reason = %q", reason)
	}
}

func TestAnEvaluationHidesTheAnswerInTheDescription(t *testing.T) {
	description := "[Alice](ref:person_000001) and [Bob](ref:person_000002) at the lake."
	if got := describedFor(description, "person_000001"); got != "someone and Bob at the lake." {
		t.Fatalf("description = %q", got)
	}
	if got := describedFor(description, ""); got != "Alice and Bob at the lake." {
		t.Fatalf("description = %q", got)
	}
}

func TestInParallelSkipsAFailedModelCallAndStopsAfterFive(t *testing.T) {
	var ran atomic.Int64
	err := inParallel(context.Background(), "a pass", 20, 3, io.Discard, func(ctx context.Context, index int) error {
		ran.Add(1)
		if index%2 == 0 {
			return modelCallError{errors.New("overloaded")}
		}
		return nil
	})
	if err != nil || ran.Load() != 20 {
		t.Fatalf("with every other call failing: ran %d of 20, %v", ran.Load(), err)
	}
	ran.Store(0)
	err = inParallel(context.Background(), "a pass", 20, 1, io.Discard, func(ctx context.Context, index int) error {
		ran.Add(1)
		return modelCallError{errors.New("overloaded")}
	})
	if err == nil || ran.Load() != 5 {
		t.Fatalf("with every call failing: ran %d, %v; want a stop after five", ran.Load(), err)
	}
	ran.Store(0)
	if err := inParallel(context.Background(), "a pass", 20, 1, io.Discard, func(ctx context.Context, index int) error {
		ran.Add(1)
		return errors.New("the store refused")
	}); err == nil || ran.Load() != 1 {
		t.Fatalf("with a store failing: ran %d, %v; want a stop at once", ran.Load(), err)
	}
}

// matchOnce runs MatchPeople with no model over the photos, faces, links and
// stranger groups given, and answers what it proposed by photo|person.
func matchOnce(t *testing.T, storedPhotos []photos.Photo, faces []photos.Face, links []photos.PhotoPerson, strangers []photos.FaceGroup) map[string]photos.PhotoPersonProposal {
	t.Helper()
	services := newFakeServices(t)
	routes := map[string]http.HandlerFunc{
		"GET /faces": answerJSON(faces), "GET /photo-people": answerJSON(links), "GET /photos": answerJSON(storedPhotos),
		"GET /face-groups":   answerJSON(strangers),
		"POST /photo-people": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusCreated); w.Write([]byte(`{}`)) },
	}
	for _, group := range strangers {
		routes["GET /face-groups/"+group.ID] = answerJSON(group)
	}
	options := DefaultMatchPeopleOptions()
	options.Operator = "person_000009"
	options.PhotoStoreURL = services.serve(routes)
	options.MultichatURL = services.serve(map[string]http.HandlerFunc{"GET /conversations": answerJSON([]any{})})
	var output bytes.Buffer
	options.Output, options.DiagnosticOutput = &output, io.Discard
	if err := MatchPeople(context.Background(), options); err != nil {
		t.Fatalf("MatchPeople: %v\n%s", err, output.String())
	}
	proposals := map[string]photos.PhotoPersonProposal{}
	for _, write := range services.writesTo(http.MethodPost, "/photo-people") {
		var proposal photos.PhotoPersonProposal
		if err := json.Unmarshal(write.body, &proposal); err != nil {
			t.Fatal(err)
		}
		proposals[proposal.PhotoID+"|"+proposal.PersonID] = proposal
	}
	return proposals
}

func TestMatchPeopleUsesWhoWasThereAndLeavesStrangersAndPapersAlone(t *testing.T) {
	const day = 1262304000
	taken := func(id string, at int64, tags ...string) photos.Photo {
		return photos.Photo{ID: id, TakenAt: at, DateSource: photos.DateFromExif, Tags: tags}
	}
	storedPhotos := []photos.Photo{taken("photo_000001", day), taken("photo_000002", day), taken("photo_000003", day),
		taken("photo_000010", day+3600), taken("photo_000011", day+400*86400), taken("photo_000012", day+3600), taken("photo_000013", day+3600, privateDocumentTag)}
	faces := []photos.Face{
		face("face_000001", "photo_000001", 0, 0), face("face_000002", "photo_000002", 0, 0), face("face_000003", "photo_000003", 0, 0),
		face("face_000010", "photo_000010", 0, 0.1), // that day
		face("face_000011", "photo_000011", 0, 0.1), // another year
		face("face_000012", "photo_000012", 0, 0.1), // that day, marked as nobody known
		face("face_000013", "photo_000013", 0, 0.1), // that day, on a paper
	}
	links := []photos.PhotoPerson{}
	for index := range 3 {
		links = append(links, photos.PhotoPerson{ID: fmt.Sprintf("photo_person_%06d", index+1), PhotoID: faces[index].PhotoID, PersonID: "person_000001",
			FaceID: faces[index].ID, Status: photos.PhotoPersonConfirmed, DecidedBy: "a person"})
	}
	proposals := matchOnce(t, storedPhotos, faces, links, []photos.FaceGroup{{ID: "face_group_000001", Status: photos.FaceGroupNotKnown,
		Members: []photos.FaceGroupMember{{FaceID: "face_000012", PhotoID: "photo_000012"}}}})
	if len(proposals) != 2 {
		t.Fatalf("proposed %v, want the two faces that are neither a stranger's nor on a paper", proposals)
	}
	thatDay := proposals["photo_000010|person_000001"]
	if thatDay.Status != photos.PhotoPersonConfirmed || !strings.Contains(thatDay.Evidence, "They are confirmed on 3 other photos of the same occasion.") ||
		thatDay.DecidedBy != matcherName+": face match, and they were there that day" {
		t.Errorf("the face from the same day = %+v, want confirmed because they were there", thatDay)
	}
	if another := proposals["photo_000011|person_000001"]; another.Status != photos.PhotoPersonSuggested {
		t.Errorf("the face from another year = %+v, want suggested", another)
	}
}

func TestMatchPeopleSuggestsWhomADescriptionNamesAndNoLinkDoes(t *testing.T) {
	storedPhotos := []photos.Photo{
		{ID: "photo_000001", Description: "[Alice](ref:person_000001) with [Bob](ref:person_000002) and [Alice](ref:person_000001) again."},
		{ID: "photo_000002", Description: "[Alice](ref:person_000001)'s passport.", Tags: []string{privateDocumentTag}},
	}
	links := []photos.PhotoPerson{{ID: "photo_person_000001", PhotoID: "photo_000001", PersonID: "person_000002", Status: photos.PhotoPersonRejected, DecidedBy: "a person"}}
	proposals := matchOnce(t, storedPhotos, nil, links, nil)
	proposal, proposed := proposals["photo_000001|person_000001"]
	if len(proposals) != 1 || !proposed || proposal.Status != photos.PhotoPersonSuggested || proposal.FaceID != "" {
		t.Fatalf("proposed %v, want only the person named and never decided, with no face", proposals)
	}
}
