package facepasses

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/peoplematching"
)

// knownCase is one candidate on one photo whose right answer a person gave.
type knownCase struct {
	kind   string
	link   photos.PhotoPerson
	hide   hidden
	inIt   bool
	weight float64 // how alike the face and the person are, for sampling
}

// hardestLikeness keeps the evaluation to faces as unlike the person's others
// as the suggestions the photo check is asked about; closer ones are settled
// by the face match and would only flatter the score.
const hardestLikeness = 0.55

// strangersCompared is how many faces of strangers an evaluation compares
// with everyone, to find look-alikes among.
const strangersCompared = 1000

// decidedByAPerson says whether a person, not a pass, decided a link.
func decidedByAPerson(link photos.PhotoPerson) bool {
	return link.DecidedBy != "" && !strings.HasPrefix(link.DecidedBy, matcherName) && !strings.HasPrefix(link.DecidedBy, photoCheckerName)
}

// knownCases gathers the cases an evaluation may ask, each kind sorted by
// how alike the face and the person are:
//
//   - someone a person confirmed, whose face is not an easy match;
//   - someone a person rejected on that photo;
//   - for a face a person marked as nobody they know, the known person it is
//     most like, who is not otherwise on the photo.
func (c *photoChecker) knownCases() map[string][]knownCase {
	cases := map[string][]knownCase{}
	known := map[string][]peoplematching.Face{}
	for personID, faceIDs := range c.confirmedFaces {
		for _, faceID := range faceIDs {
			known[personID] = append(known[personID], peoplematching.Face{ID: faceID, Embedding: c.embeddings[faceID]})
		}
	}
	add := func(each knownCase) { cases[each.kind] = append(cases[each.kind], each) }
	linked := map[string]bool{}
	for photoID, links := range c.linksOfPhoto {
		for _, link := range links {
			linked[photoID+"|"+link.PersonID] = true
			face, hasFace := c.faces[link.FaceID]
			if !hasFace || !decidedByAPerson(link) || len(c.confirmedFaces[link.PersonID]) < 4 || slices.Contains(c.photos[photoID].Tags, privateDocumentTag) {
				continue
			}
			likeness := c.closeness(face.ID, link.PersonID)
			shown := knownCase{link: link, hide: hidden{linkID: link.ID, personID: link.PersonID}, weight: likeness}
			switch link.Status {
			case photos.PhotoPersonConfirmed:
				if likeness < hardestLikeness {
					shown.kind, shown.inIt = "confirmed by a person", true
					add(shown)
				}
			case photos.PhotoPersonRejected:
				shown.kind = "rejected by a person"
				add(shown)
			}
		}
	}
	strangers := make([]string, 0, len(c.strangers))
	for faceID := range c.strangers {
		strangers = append(strangers, faceID)
	}
	sort.Strings(strangers)
	for _, faceID := range spread(strangers, strangersCompared) {
		face, loaded := c.faces[faceID]
		if !loaded || face.Box.Right-face.Box.Left < minimumFaceWidthToMatch || slices.Contains(c.photos[face.PhotoID].Tags, privateDocumentTag) {
			continue
		}
		scores := peoplematching.ScorePeople(peoplematching.Face{ID: faceID, Embedding: c.embeddings[faceID]}, known)
		if len(scores) == 0 || scores[0].Similarity < 0.25 || linked[face.PhotoID+"|"+scores[0].PersonID] || scores[0].References < 4 {
			continue
		}
		add(knownCase{kind: "a stranger's nearest look-alike", weight: scores[0].Similarity,
			link: photos.PhotoPerson{ID: "stranger " + faceID, PhotoID: face.PhotoID, PersonID: scores[0].PersonID, FaceID: faceID, Status: photos.PhotoPersonSuggested},
			hide: hidden{linkID: "stranger " + faceID, strangerID: faceID, personID: scores[0].PersonID}})
	}
	for _, each := range cases {
		sort.Slice(each, func(i, j int) bool {
			if each[i].weight != each[j].weight {
				return each[i].weight > each[j].weight
			}
			return each[i].link.ID < each[j].link.ID
		})
	}
	return cases
}

// evaluate asks the model about links a person already decided, with the
// decision hidden, and reports how often it is right at each confidence. It
// writes nothing.
func (c *photoChecker) evaluate(ctx context.Context, options MatchPeopleOptions) error {
	kinds := []string{"confirmed by a person", "rejected by a person", "a stranger's nearest look-alike"}
	byKind := c.knownCases()
	chosen := []knownCase{}
	for index, kind := range kinds {
		// Half the questions have the answer yes, and a quarter each no.
		share := options.ModelCheck / 2
		if index > 0 {
			share = options.ModelCheck / 4
		}
		picked := byKind[kind]
		if kind == "a stranger's nearest look-alike" {
			// The closest look-alikes are the ones a matcher proposes.
			picked = picked[:min(len(picked), 4*share)]
		}
		picked = spread(picked, share)
		fmt.Fprintf(c.output, "%s: %d of %d\n", kind, len(picked), len(byKind[kind]))
		chosen = append(chosen, picked...)
	}
	type judged struct {
		knownCase
		answer photoAnswer
		held   string
	}
	var mutex sync.Mutex
	all := []judged{}
	err := inParallel(ctx, len(chosen), options.ModelCheckParallel, c.web.Diagnostics, func(ctx context.Context, index int) error {
		each := chosen[index]
		q, err := c.question(ctx, each.link.PhotoID, []photos.PhotoPerson{each.link}, each.hide)
		if err != nil {
			return fmt.Errorf("%s: %w", each.link.PhotoID, err)
		}
		answers, _, err := c.ask(ctx, q)
		if err != nil {
			return modelCallError{fmt.Errorf("%s: %w", each.link.PhotoID, err)}
		}
		answer := answers[each.link.PersonID]
		// Whether the confirmation would stand up to the other checks, told
		// apart from the model's own answer.
		held := ""
		if answer.InPhoto == "yes" && c.closenessOfBox(q, answer.Face, each.link.PersonID) < contradictingSimilarity {
			held = "held back: unlike"
		}
		// A rejection says which face is not them; finding them in another box
		// does not contradict it.
		if !each.inIt && answer.InPhoto == "yes" && boxOf(q, each.link.FaceID) != answer.Face {
			answer.InPhoto = "yes, as another face"
		}
		if right := map[bool]string{true: "yes", false: "no"}[each.inIt]; answer.InPhoto != right {
			fmt.Fprintf(c.output, "%s, %s on %s (%s, likeness %.2f): said %s at %.2f %s %s\n", each.kind, each.link.PersonID, each.link.PhotoID, each.link.FaceID, each.weight,
				answer.InPhoto, answer.Confidence, held, answer.Reason)
		}
		mutex.Lock()
		all = append(all, judged{each, answer, held})
		mutex.Unlock()
		return nil
	})
	for _, sure := range []float64{0, 0.7, 0.8, 0.85, 0.9, 0.95} {
		fmt.Fprintf(c.output, "at %.2f or surer:", sure)
		for _, kind := range kinds {
			total, yes, elsewhere, no := 0, 0, 0, 0
			for _, each := range all {
				if each.kind != kind {
					continue
				}
				total++
				if each.answer.Confidence >= sure && each.held == "" {
					switch each.answer.InPhoto {
					case "yes":
						yes++
					case "yes, as another face":
						elsewhere++
					case "no":
						no++
					}
				}
			}
			fmt.Fprintf(c.output, " | %s: %d yes, %d as another face, %d no of %d", kind, yes, elsewhere, no, total)
		}
		fmt.Fprintln(c.output)
	}
	return err
}

// boxOf is the number of the box around a face, -1 when it has none.
func boxOf(q photoQuestion, faceID string) int {
	for _, each := range q.numbered {
		if each.face.ID == faceID {
			return each.number
		}
	}
	return -1
}

// closenessOfBox is how alike the face in a numbered box and a person are; 1
// when no clear face is in it, since nothing then contradicts the answer.
func (c *photoChecker) closenessOfBox(q photoQuestion, number int, personID string) float64 {
	for _, each := range q.numbered {
		if each.number == number && each.face.Box.Right-each.face.Box.Left >= minimumFaceWidthToMatch && each.face.DetectionScore >= minimumDetectionScoreToMatch {
			return c.closeness(each.face.ID, personID)
		}
	}
	return 1
}
