package facepasses

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/messagecitation"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/occasion"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/peoplematching"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/photocontext"
)

// matcherName is who MatchPeople says proposed and decided its links.
const matcherName = "photo-match-people"

// Faces smaller than this share of the thumbnail's width, or found with less
// certainty, are too unsure to match.
const (
	minimumFaceWidthToMatch      = 0.035
	minimumDetectionScoreToMatch = 0.6
)

// privateDocumentTag marks photos of papers and cards their owner keeps out
// of every view. No pass links people to one or shows one to a model.
const privateDocumentTag = "private-document"

// wellCoveredOccasion is how many photos of one occasion a person is
// confirmed on before a description naming them on another adds nothing: a
// wedding's couple are named on every photo of it.
const wellCoveredOccasion = 10

// MatchPeople proposes who is in each photo. It reads every face
// photo-store holds, the people already confirmed on photos, who was
// confirmed on other photos of the same occasion, and each photo's context —
// the chat a photo was sent in (multichat's room members, or the sender in a
// big channel) and the people a transcript citing it links — and writes
// links through POST /photo-people:
//
//   - confirmed, when a face is close to a person's confirmed faces, clearly
//     closer than to anyone else, and the context names that person or they
//     were there;
//   - suggested, when a face is close but nothing else says it is them, or
//     when it is a weaker match for someone who was there;
//   - suggested, when a face recurs across one person's chat photos (how a
//     person with no confirmed photo gets a first set);
//   - suggested, with no face, when the photo's description links a person
//     no link names, so that the links hold everyone the archive says is in
//     a photo.
//
// It proposes nobody for a face in a group a person marked as nobody they
// know, and nothing on a photo tagged private-document.
//
// It never changes a confirmed or rejected link; photo-store refuses that.
// SeedPerson with SeedPhotoIDs confirms, on photos a person said they are
// in, the face that recurs across them, so matching has a start.
//
// With ModelCheck above zero it then shows up to that many photos with
// suggestions to a model that can see, through the bridge's POST /oneshot.
func MatchPeople(ctx context.Context, options MatchPeopleOptions) error {
	if err := checkPlumbing(options.HTTPClient, options.Output, options.DiagnosticOutput); err != nil {
		return err
	}
	web := newClient(options.HTTPClient, options.DiagnosticOutput)
	config := matcherConfig{storeURL: trimURL(options.PhotoStoreURL), sources: photocontext.Sources{
		MultichatURL: trimURL(options.MultichatURL), MultichatToken: options.MultichatToken,
		JournalURL: trimURL(options.JournalStoreURL), PeopleURL: trimURL(options.PeopleStoreURL),
		Messages: messagecitation.Store{Base: options.MessageStoreURL, Client: options.HTTPClient}}}
	if options.EvaluateModelCheck {
		return checkPhotos(ctx, web, config, options)
	}
	if err := matchPeople(ctx, web, options.Output, config, options.Operator, options.FaceModel, options.SeedPerson, options.SeedPhotoIDs, options.SeedDecidedBy, options.DryRun); err != nil {
		return err
	}
	if options.ModelCheck <= 0 {
		return nil
	}
	return checkPhotos(ctx, web, config, options)
}

// matcherConfig is where the matcher reads and writes.
type matcherConfig struct {
	storeURL string
	sources  photocontext.Sources
}

func matchPeople(ctx context.Context, web photocontext.Client, output io.Writer, config matcherConfig, operator, model, seedPerson string, seedPhotoIDs []string, seedDecidedBy string, dryRun bool) error {
	faces, err := loadFacesToMatch(ctx, web, config.storeURL, model)
	if err != nil {
		return err
	}
	facesByPhoto := map[string][]peoplematching.Face{}
	faceByID := map[string]peoplematching.Face{}
	for _, face := range faces {
		facesByPhoto[face.PhotoID] = append(facesByPhoto[face.PhotoID], face)
		faceByID[face.ID] = face
	}
	links, err := photocontext.LoadLinks(ctx, web, config.storeURL)
	if err != nil {
		return err
	}
	linked := map[string]photos.PhotoPerson{} // photo|person
	withdrawn := 0
	for _, link := range links {
		// This matcher's own confirmation rested on the face it named; when a
		// rescan retired that face the confirmation has nothing under it, so
		// it goes back to suggested. A person's confirmation stays.
		if link.Status == photos.PhotoPersonConfirmed && link.FaceID == "" && strings.HasPrefix(link.DecidedBy, matcherName) {
			if !dryRun {
				suggested, decidedBy := photos.PhotoPersonSuggested, matcherName+": the face it confirmed was retired"
				if err := patchLink(ctx, web, config.storeURL, link.ID, photos.PhotoPersonDecision{Status: &suggested, DecidedBy: &decidedBy}); err != nil {
					return err
				}
			}
			link.Status, link.DecidedBy = photos.PhotoPersonSuggested, ""
			withdrawn++
		}
		linked[link.PhotoID+"|"+link.PersonID] = link
	}
	if withdrawn > 0 {
		fmt.Fprintf(output, "returned %d of its own confirmations to suggested: their faces were retired\n", withdrawn)
	}
	storedPhotos, err := photocontext.LoadPhotos(ctx, web, config.storeURL)
	if err != nil {
		return err
	}
	private := map[string]bool{}
	for _, photo := range storedPhotos {
		if slices.Contains(photo.Tags, privateDocumentTag) {
			private[photo.ID] = true
		}
	}
	strangers, err := facesOfStrangers(ctx, web, config.storeURL)
	if err != nil {
		return err
	}
	written := map[string]int{}
	propose := func(proposal photos.PhotoPersonProposal) error {
		existing, seen := linked[proposal.PhotoID+"|"+proposal.PersonID]
		// A confirmed link that lost its face to a rescan takes the face found
		// for the same person, and stays confirmed.
		reattach := seen && existing.Status == photos.PhotoPersonConfirmed && existing.FaceID == "" && proposal.FaceID != ""
		// A rejection names the face that is not them; photo-store takes a
		// proposal of them on another face, as a suggestion.
		onAnotherFace := seen && existing.Status == photos.PhotoPersonRejected && existing.FaceID != "" && proposal.FaceID != "" && proposal.FaceID != existing.FaceID
		if onAnotherFace {
			proposal.Status, proposal.DecidedBy = photos.PhotoPersonSuggested, ""
		} else if seen && !reattach && (existing.Status != photos.PhotoPersonSuggested || proposal.Status == photos.PhotoPersonSuggested) {
			return nil
		}
		if private[proposal.PhotoID] && !reattach {
			return nil
		}
		key := proposal.PhotoID + "|" + proposal.PersonID
		stored := photos.PhotoPerson{PhotoID: proposal.PhotoID, PersonID: proposal.PersonID, FaceID: proposal.FaceID, Status: proposal.Status}
		if reattach {
			stored = existing
			stored.FaceID = proposal.FaceID
		}
		if !dryRun {
			status, body, err := web.PostJSON(ctx, config.storeURL+"/photo-people", proposal)
			if err != nil {
				return err
			}
			if status != http.StatusOK && status != http.StatusCreated {
				return fmt.Errorf("POST /photo-people %s %s: %d %s", proposal.PhotoID, proposal.PersonID, status, bytes.TrimSpace(body))
			}
			var answered photos.PhotoPerson
			if err := json.Unmarshal(body, &answered); err != nil {
				return fmt.Errorf("POST /photo-people %s %s: %w", proposal.PhotoID, proposal.PersonID, err)
			}
			if answered.Status == photos.PhotoPersonRejected {
				// They were rejected on this face before, too.
				return nil
			}
		}
		linked[key] = stored
		if reattach {
			written["reattached"]++
		} else {
			written[proposal.Status]++
		}
		return nil
	}

	if seedPerson != "" {
		if seedDecidedBy == "" {
			return fmt.Errorf("-seed-person needs -seed-decided-by: who said these photos are them")
		}
		chosen := map[string][]peoplematching.Face{}
		for _, photoID := range seedPhotoIDs {
			if photoFaces := facesByPhoto[strings.TrimSpace(photoID)]; len(photoFaces) > 0 {
				chosen[strings.TrimSpace(photoID)] = photoFaces
			}
		}
		for _, seed := range peoplematching.SeedFaces(chosen) {
			if err := propose(photos.PhotoPersonProposal{PhotoID: seed.PhotoID, PersonID: seedPerson, FaceID: seed.ID, Status: photos.PhotoPersonConfirmed,
				Confidence: 1, Evidence: "The person said this photo is them; this face recurs across the photos they named.", ProposedBy: matcherName, DecidedBy: seedDecidedBy}); err != nil {
				return err
			}
		}
	}

	reader, err := photocontext.NewReader(ctx, web, config.sources, operator)
	if err != nil {
		return err
	}
	// A face confirmed as someone, or marked as nobody known, is settled:
	// scoring it, or reading its photo's context, which takes several
	// requests, would change nothing.
	settled := map[string]bool{}
	for faceID := range strangers {
		settled[faceID] = true
	}
	currentLinks := make([]photos.PhotoPerson, 0, len(linked))
	for _, link := range linked {
		currentLinks = append(currentLinks, link)
		if link.Status == photos.PhotoPersonConfirmed && link.FaceID != "" {
			settled[link.FaceID] = true
		}
	}
	undecided := []peoplematching.Face{}
	undecidedPhotos := map[string]bool{}
	for _, face := range faces {
		if !settled[face.ID] && !private[face.PhotoID] {
			undecided = append(undecided, face)
			undecidedPhotos[face.PhotoID] = true
		}
	}
	contextOf := map[string]map[string]string{}
	for _, photo := range storedPhotos {
		if !undecidedPhotos[photo.ID] {
			continue
		}
		named, err := reader.PeopleOf(ctx, photo)
		if err != nil {
			return err
		}
		contextOf[photo.ID] = named
	}

	references := func() map[string][]peoplematching.Face {
		byPerson := map[string][]peoplematching.Face{}
		for _, link := range linked {
			if link.Status == photos.PhotoPersonConfirmed && link.FaceID != "" {
				if face, known := faceByID[link.FaceID]; known {
					byPerson[link.PersonID] = append(byPerson[link.PersonID], face)
				}
			}
		}
		return byPerson
	}

	// First: match every undecided face against the people already confirmed.
	occasions := occasion.New(storedPhotos, currentLinks)
	known, covered := references(), 0
	for personID, faces := range known {
		known[personID] = peoplematching.FacesThatShowTheirOwner(faces, occasions.Same)
		covered += len(faces) - len(known[personID])
	}
	if covered > 0 {
		fmt.Fprintf(output, "%s too covered to find anyone by\n", countOf(covered, "confirmed face"))
	}
	for _, face := range undecided {
		around := peoplematching.Around{Named: map[string]bool{}, Present: map[string]bool{}}
		for personID := range contextOf[face.PhotoID] {
			around.Named[personID] = true
		}
		present := occasions.People(face.PhotoID)
		for personID := range present {
			around.Present[personID] = true
		}
		verdict := peoplematching.Decide(peoplematching.ScorePeople(face, known), around)
		if verdict.Status == "" {
			continue
		}
		evidence := fmt.Sprintf("Face matches %d confirmed photos of [them](ref:%s) (similarity %.2f).", len(known[verdict.PersonID]), verdict.PersonID, verdict.Similarity)
		if reason, named := contextOf[face.PhotoID][verdict.PersonID]; named {
			evidence += " The photo was " + reason + ", which names them."
		}
		if verdict.Present {
			evidence += fmt.Sprintf(" They are confirmed on %s of the same occasion.", countOf(present[verdict.PersonID], "other photo"))
		}
		proposal := photos.PhotoPersonProposal{PhotoID: face.PhotoID, PersonID: verdict.PersonID, FaceID: face.ID, Status: verdict.Status,
			Confidence: verdict.Similarity, Evidence: evidence, ProposedBy: matcherName}
		if verdict.Status == photos.PhotoPersonConfirmed {
			proposal.DecidedBy = matcherName + ": face match and context agree"
			if !verdict.InContext {
				proposal.DecidedBy = matcherName + ": face match, and they were there that day"
			}
		}
		if err := propose(proposal); err != nil {
			return err
		}
	}

	// Then: for each person the context names who has no confirmed face, the
	// face that recurs across their one-to-one photos, leaving out faces of
	// people already known and faces already linked to anyone.
	// Only photos whose context names one person besides the operator: in a
	// group chat the face that recurs is one member's, and nothing here says
	// whose, so a cluster there would be suggested as every member.
	photosOfPerson := map[string][]string{}
	for photoID, named := range contextOf {
		var others []string
		for personID := range named {
			if personID != operator {
				others = append(others, personID)
			}
		}
		if len(others) == 1 {
			photosOfPerson[others[0]] = append(photosOfPerson[others[0]], photoID)
		}
	}
	// A face already linked to someone, any status, is not offered again.
	claimedFaces := map[string]bool{}
	for _, link := range linked {
		if link.FaceID != "" {
			claimedFaces[link.FaceID] = true
		}
	}
	people := make([]string, 0, len(photosOfPerson))
	for personID := range photosOfPerson {
		people = append(people, personID)
	}
	sort.Strings(people)
	for _, personID := range people {
		if len(known[personID]) > 0 {
			continue
		}
		var candidates []peoplematching.Face
		for _, photoID := range photosOfPerson[personID] {
			for _, face := range facesByPhoto[photoID] {
				if claimedFaces[face.ID] || settled[face.ID] {
					continue
				}
				if scores := peoplematching.ScorePeople(face, known); len(scores) > 0 && scores[0].Similarity >= peoplematching.SuggestSimilarity {
					continue
				}
				candidates = append(candidates, face)
			}
		}
		cluster := peoplematching.ClusterInContext(candidates)
		for _, face := range cluster {
			claimedFaces[face.ID] = true
			if err := propose(photos.PhotoPersonProposal{PhotoID: face.PhotoID, PersonID: personID, FaceID: face.ID, Status: photos.PhotoPersonSuggested,
				Confidence: 0.5, ProposedBy: matcherName,
				Evidence: fmt.Sprintf("The same face recurs on %d photos whose chats name [them](ref:%s); this photo was %s.", len(cluster), personID, contextOf[face.PhotoID][personID])}); err != nil {
				return err
			}
		}
	}
	// Last: the people a photo's description links and no link names. Whoever
	// described it knew something; the photo check looks for them.
	named := 0
	for _, photo := range storedPhotos {
		seen := map[string]bool{}
		for _, match := range personReference.FindAllStringSubmatch(photo.Description, -1) {
			personID := match[1]
			if _, exists := linked[photo.ID+"|"+personID]; exists || seen[personID] || private[photo.ID] {
				continue
			}
			seen[personID] = true
			if occasions.Photos(photo.ID, personID) >= wellCoveredOccasion {
				continue
			}
			named++
			if err := propose(photos.PhotoPersonProposal{PhotoID: photo.ID, PersonID: personID, Status: photos.PhotoPersonSuggested,
				Confidence: 0.3, ProposedBy: matcherName, Evidence: fmt.Sprintf("The photo's description names [them](ref:%s).", personID)}); err != nil {
				return err
			}
		}
	}
	mode := "wrote"
	if dryRun {
		mode = "would write"
	}
	fmt.Fprintf(output, "%d faces on %d photos; %d faces undecided, on %d photos; %s %d confirmed and %d suggested links, of them %d from descriptions, and gave %d confirmed links their face again\n",
		len(faces), len(facesByPhoto), len(undecided), len(undecidedPhotos), mode, written[photos.PhotoPersonConfirmed], written[photos.PhotoPersonSuggested], named, written["reattached"])
	return nil
}

// countOf writes a count with its noun: "1 other photo", "3 other photos".
func countOf(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", count, noun)
}

// facesOfStrangers answers the faces in groups a person marked as nobody
// they know.
func facesOfStrangers(ctx context.Context, web photocontext.Client, storeURL string) (map[string]bool, error) {
	strangers := map[string]bool{}
	for offset := 0; ; offset += 1000 {
		var groups []photos.FaceGroup
		if err := web.GetJSON(ctx, fmt.Sprintf("%s/face-groups?limit=1000&offset=%d&status=%s", storeURL, offset, photos.FaceGroupNotKnown), nil, &groups); err != nil {
			return nil, fmt.Errorf("face groups marked as nobody known: %w", err)
		}
		for _, group := range groups {
			var full photos.FaceGroup
			if err := web.GetJSON(ctx, storeURL+"/face-groups/"+url.PathEscape(group.ID), nil, &full); err != nil {
				return nil, fmt.Errorf("face group %s: %w", group.ID, err)
			}
			for _, member := range full.Members {
				strangers[member.FaceID] = true
			}
		}
		if len(groups) < 1000 {
			return strangers, nil
		}
	}
}

func loadFacesToMatch(ctx context.Context, web photocontext.Client, storeURL, model string) ([]peoplematching.Face, error) {
	var faces []peoplematching.Face
	after := ""
	for {
		query := url.Values{"model": {model}, "include_embeddings": {"true"}, "limit": {"5000"}}
		if after != "" {
			query.Set("after", after)
		}
		var page []photos.Face
		if err := web.GetJSON(ctx, storeURL+"/faces?"+query.Encode(), nil, &page); err != nil {
			return nil, fmt.Errorf("faces: %w", err)
		}
		for _, face := range page {
			if face.DetectionScore < minimumDetectionScoreToMatch || face.Box.Right-face.Box.Left < minimumFaceWidthToMatch {
				continue
			}
			embedding, err := peoplematching.DecodeEmbedding(face.EmbeddingFloat32Base64)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", face.ID, err)
			}
			faces = append(faces, peoplematching.Face{ID: face.ID, PhotoID: face.PhotoID, Embedding: embedding})
		}
		if len(page) < 5000 {
			return faces, nil
		}
		after = page[len(page)-1].ID
	}
}
