package occasion

import (
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
)

const hour = 3600

func confirmed(photoID, personID, faceID string) photos.PhotoPerson {
	return photos.PhotoPerson{PhotoID: photoID, PersonID: personID, FaceID: faceID, Status: photos.PhotoPersonConfirmed}
}

func TestAPersonIsThereWhenConfirmedOnAnotherPhotoOfTheSameHours(t *testing.T) {
	day := int64(1_700_000_000)
	index := New([]photos.Photo{
		{ID: "photo_000001", TakenAt: day, DateSource: photos.DateFromExif},
		{ID: "photo_000002", TakenAt: day + 5*hour, DateSource: photos.DateFromExif},
		{ID: "photo_000003", TakenAt: day + hour, DateSource: photos.DateFromExif},
		{ID: "photo_000004", TakenAt: day + 20*hour, DateSource: photos.DateFromExif},
		// A copied file's modification time says nothing about the day.
		{ID: "photo_000005", TakenAt: day, DateSource: photos.DateFromMtime},
	}, []photos.PhotoPerson{
		confirmed("photo_000002", "person_000001", "face_000002"),
		confirmed("photo_000003", "person_000001", "face_000003"),
		confirmed("photo_000004", "person_000002", "face_000004"),
		confirmed("photo_000005", "person_000003", "face_000005"),
		{PhotoID: "photo_000003", PersonID: "person_000004", FaceID: "face_000009", Status: photos.PhotoPersonSuggested},
	})
	present := index.People("photo_000001")
	if len(present) != 1 || present["person_000001"] != 2 {
		t.Fatalf("people around photo_000001 = %v, want only person_000001, on two photos", present)
	}
	if got := strings.Join(index.Faces("photo_000001", "person_000001"), ","); got != "face_000003,face_000002" {
		t.Errorf("faces = %s, want the closest in time first", got)
	}
	if index.Photos("photo_000003", "person_000001") != 1 {
		t.Error("a photo counted its own confirmed link as another photo of the occasion")
	}
	if !index.Same("photo_000001", "photo_000003") || index.Same("photo_000001", "photo_000004") || index.Same("photo_000001", "photo_000005") {
		t.Error("only photos taken within the window, with times worth trusting, share an occasion")
	}
	if len(index.People("photo_000005")) != 0 {
		t.Error("a photo dated by its file's modification time was placed on an occasion")
	}
}
