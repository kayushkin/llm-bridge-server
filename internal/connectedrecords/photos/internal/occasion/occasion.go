// Package occasion says who was around when a photo was taken: the people
// confirmed on other photos taken within a few hours of it. Someone already
// confirmed at a party at nine is far likelier than anyone else to be the
// blurred face at ten, so a weak face match with them is worth more than the
// same match with a person last seen in another year.
package occasion

import (
	"sort"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
)

// Window is how far apart two photos may be taken and still count as one
// occasion.
const Window = 6 * time.Hour

// appearance is one photo a person is confirmed on.
type appearance struct {
	takenAt int64
	photoID string
	faceID  string
}

// Index holds, for each person, the photos they are confirmed on that have a
// time worth trusting.
type Index struct {
	takenAt     map[string]int64
	appearances map[string][]appearance
}

// timeIsTrusted says whether a photo's date is close enough to when it was
// taken to place it on an occasion. A file's modification time is reset by
// copying, and an upload can come years later.
func timeIsTrusted(photo photos.Photo) bool {
	if photo.TakenAt == 0 {
		return false
	}
	switch photo.DateSource {
	case photos.DateFromExif, photos.DateFromGooglePhotos, photos.DateFromFilename, photos.DateFromMessage:
		return true
	}
	return false
}

// New indexes the confirmed links of the photos given.
func New(storedPhotos []photos.Photo, links []photos.PhotoPerson) *Index {
	index := &Index{takenAt: map[string]int64{}, appearances: map[string][]appearance{}}
	for _, photo := range storedPhotos {
		if timeIsTrusted(photo) {
			index.takenAt[photo.ID] = photo.TakenAt
		}
	}
	for _, link := range links {
		if takenAt, trusted := index.takenAt[link.PhotoID]; trusted && link.Status == photos.PhotoPersonConfirmed {
			index.appearances[link.PersonID] = append(index.appearances[link.PersonID], appearance{takenAt, link.PhotoID, link.FaceID})
		}
	}
	for _, each := range index.appearances {
		sort.Slice(each, func(i, j int) bool { return each[i].takenAt < each[j].takenAt })
	}
	return index
}

// Same says whether two photos were taken on one occasion. A photo with no
// time worth trusting shares an occasion with none.
func (index *Index) Same(photoID, otherPhotoID string) bool {
	takenAt, trusted := index.takenAt[photoID]
	other, otherTrusted := index.takenAt[otherPhotoID]
	return trusted && otherTrusted && distance(takenAt, other) <= int64(Window/time.Second)
}

// around is a person's appearances within Window of a photo, the photo itself
// left out.
func (index *Index) around(photoID, personID string) []appearance {
	takenAt, trusted := index.takenAt[photoID]
	if !trusted {
		return nil
	}
	all := index.appearances[personID]
	window := int64(Window / time.Second)
	from := sort.Search(len(all), func(i int) bool { return all[i].takenAt >= takenAt-window })
	to := sort.Search(len(all), func(i int) bool { return all[i].takenAt > takenAt+window })
	found := []appearance{}
	for _, each := range all[from:to] {
		if each.photoID != photoID {
			found = append(found, each)
		}
	}
	return found
}

// Photos answers how many other photos of the same occasion a person is
// confirmed on.
func (index *Index) Photos(photoID, personID string) int {
	return len(index.around(photoID, personID))
}

// Faces answers a person's confirmed faces on other photos of the same
// occasion, the closest in time first: what they looked like and wore then.
func (index *Index) Faces(photoID, personID string) []string {
	found := index.around(photoID, personID)
	takenAt := index.takenAt[photoID]
	sort.SliceStable(found, func(i, j int) bool {
		return distance(found[i].takenAt, takenAt) < distance(found[j].takenAt, takenAt)
	})
	faces := []string{}
	for _, each := range found {
		if each.faceID != "" {
			faces = append(faces, each.faceID)
		}
	}
	return faces
}

// People answers everyone confirmed on other photos of the same occasion,
// with how many each is on.
func (index *Index) People(photoID string) map[string]int {
	present := map[string]int{}
	for personID := range index.appearances {
		if count := index.Photos(photoID, personID); count > 0 {
			present[personID] = count
		}
	}
	return present
}

func distance(a, b int64) int64 {
	if a > b {
		return a - b
	}
	return b - a
}
