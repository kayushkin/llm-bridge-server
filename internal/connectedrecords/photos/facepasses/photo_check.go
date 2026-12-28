package facepasses

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/occasion"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/peoplematching"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/photocontext"
	"github.com/kayushkin/llm-bridge/msg"
)

// photoCheckerName is who the photo check says decided a link. It differs
// from matcherName because MatchPeople withdraws its own confirmations when
// the face under one is retired, while the photo check may confirm someone
// whose face no box holds.
const photoCheckerName = "photo-people-check"

// photoCheckMarker starts the sentence a photo check adds to a link's
// evidence, and marks a link as already asked.
const photoCheckMarker = "Looking at the whole photo,"

// faceOnlyCheckMarker started the sentence of the check this one replaced,
// which showed a model one small cut-out face and nothing around it. Its
// answers are dropped from a link's evidence when the link is asked again.
const faceOnlyCheckMarker = "A model compared the face with"

// Limits on what one photo check shows and believes.
const (
	candidatesPerPhoto    = 6
	numberedFacesPerPhoto = 24
	facesCutPerPhoto      = 6
	knownFacesPerPerson   = 5
	sameDayFigures        = 2
	// smallestNumberedFace is the narrowest face, as a share of the photo's
	// width, that gets a number.
	smallestNumberedFace = 0.012
	// contradictingSimilarity is how unlike a person's confirmed faces a
	// clear face must be for the photo check's yes to be left to a person.
	contradictingSimilarity = 0.15
)

// personReference finds the person ids in markdown chips.
var personReference = regexp.MustCompile(`ref:(person_[0-9]{6,})`)

const photoCheckSchema = `{"type":"object","properties":{"people":{"type":"array","items":{"type":"object","properties":{` +
	`"person_id":{"type":"string","description":"the candidate's id"},` +
	`"in_photo":{"type":"string","enum":["yes","no","cannot_tell"]},` +
	`"face":{"type":"integer","description":"the number of the box that is them; 0 when they are in the photo but no box is, or when they are not in it"},` +
	`"confidence":{"type":"number","description":"0 to 1: how likely this answer is right"},` +
	`"reason":{"type":"string","description":"one or two sentences: what you saw that decides it"}},` +
	`"required":["person_id","in_photo","face","confidence","reason"]}}},"required":["people"]}`

const photoCheckSystemPrompt = `You help the owner of a private photo archive keep its record of who is in each photo. ` +
	`You see one whole photo with a numbered box around each face, the undecided faces enlarged, and for each ` +
	`candidate a row of pictures already confirmed as them: faces with the year each was taken and, when there are ` +
	`any, their figure on other photos of the same occasion, labeled "same day". You also read what the archive ` +
	`knows: when and where the photo was taken or sent, who was in that chat, what was said around it, an earlier ` +
	`description, and who was confirmed on other photos of the same occasion.` + "\n\n" +
	`Say for each candidate whether they are in the photo, and which numbered box is them. Weigh everything ` +
	`together. On the same day clothes, hair, glasses and jewelry settle a face too small or turned to compare. ` +
	`Across years judge by what lasts: the shape and spacing of the eyes, nose, brows, ears and jaw, allowing for ` +
	`age, weight, hair, beard and makeup. Someone who posts photos of an event is often not in them. A candidate ` +
	`was proposed by a face matcher or by an earlier description, and either can be wrong: relatives and friends ` +
	`of the same age and hair are its usual mistakes, so look for what does not fit before you say yes. Two ` +
	`candidates cannot be the same box.` + "\n\n" +
	`Answer "cannot_tell" when the photo does not show enough. Be calibrated: of the answers you give 0.9, nine in ten are right.`

// photoChecker shows a model that can see whole photos with undecided
// people, and settles each on its answer.
type photoChecker struct {
	web                                  photocontext.Client
	output                               io.Writer
	storeURL, bridgeURL, peopleURL, role string
	messages                             *messageReader
	operator                             string

	photos         map[string]photos.Photo
	faces          map[string]photos.Face
	embeddings     map[string][]float32
	facesOfPhoto   map[string][]photos.Face // left to right
	linksOfPhoto   map[string][]photos.PhotoPerson
	confirmedFaces map[string][]string // person id → face ids
	occasions      *occasion.Index
	strangers      map[string]bool

	mutex      sync.Mutex
	persons    map[string]person
	thumbnails map[string]image.Image
}

func newPhotoChecker(ctx context.Context, web photocontext.Client, config matcherConfig, options MatchPeopleOptions) (*photoChecker, error) {
	c := &photoChecker{web: web, output: options.Output, storeURL: config.storeURL, bridgeURL: trimURL(options.BridgeURL),
		peopleURL: trimURL(options.PeopleStoreURL), role: options.ModelCheckRole, operator: options.Operator,
		messages: newMessageReader(web, trimURL(options.MessageStoreURL), trimURL(options.MultichatURL), options.MultichatToken),
		photos:   map[string]photos.Photo{}, faces: map[string]photos.Face{}, embeddings: map[string][]float32{},
		facesOfPhoto: map[string][]photos.Face{}, linksOfPhoto: map[string][]photos.PhotoPerson{}, confirmedFaces: map[string][]string{},
		persons: map[string]person{}, thumbnails: map[string]image.Image{}}
	storedPhotos, err := photocontext.LoadPhotos(ctx, web, config.storeURL)
	if err != nil {
		return nil, err
	}
	for _, photo := range storedPhotos {
		c.photos[photo.ID] = photo
	}
	if err := c.loadFaces(ctx, options.FaceModel); err != nil {
		return nil, err
	}
	links, err := photocontext.LoadLinks(ctx, web, config.storeURL)
	if err != nil {
		return nil, err
	}
	c.occasions = occasion.New(storedPhotos, links)
	confirmed := map[string][]peoplematching.Face{}
	for _, link := range links {
		c.linksOfPhoto[link.PhotoID] = append(c.linksOfPhoto[link.PhotoID], link)
		if face, known := c.faces[link.FaceID]; known && link.Status == photos.PhotoPersonConfirmed {
			confirmed[link.PersonID] = append(confirmed[link.PersonID], peoplematching.Face{ID: face.ID, PhotoID: face.PhotoID, Embedding: c.embeddings[face.ID]})
		}
	}
	for personID, faces := range confirmed {
		for _, face := range peoplematching.FacesThatShowTheirOwner(faces, c.occasions.Same) {
			c.confirmedFaces[personID] = append(c.confirmedFaces[personID], face.ID)
		}
	}
	c.strangers, err = facesOfStrangers(ctx, web, config.storeURL)
	return c, err
}

// loadFaces reads every face's box and embedding.
func (c *photoChecker) loadFaces(ctx context.Context, model string) error {
	after := ""
	for {
		query := url.Values{"model": {model}, "limit": {"5000"}, "include_embeddings": {"true"}}
		if after != "" {
			query.Set("after", after)
		}
		var page []photos.Face
		if err := c.web.GetJSON(ctx, c.storeURL+"/faces?"+query.Encode(), nil, &page); err != nil {
			return fmt.Errorf("faces: %w", err)
		}
		for _, face := range page {
			embedding, err := peoplematching.DecodeEmbedding(face.EmbeddingFloat32Base64)
			if err != nil {
				return fmt.Errorf("%s: %w", face.ID, err)
			}
			c.embeddings[face.ID] = embedding
			face.EmbeddingFloat32Base64 = ""
			c.faces[face.ID] = face
			c.facesOfPhoto[face.PhotoID] = append(c.facesOfPhoto[face.PhotoID], face)
		}
		if len(page) < 5000 {
			break
		}
		after = page[len(page)-1].ID
	}
	for _, each := range c.facesOfPhoto {
		sort.SliceStable(each, func(i, j int) bool { return each[i].Box.Left < each[j].Box.Left })
	}
	return nil
}

// mayStillBeAsked says whether a link is open to the photo check: a
// suggestion, or a rejection by the check this one replaced, which saw only a
// small face cut out of the photo. A person's rejection stands.
func mayStillBeAsked(link photos.PhotoPerson) bool {
	return link.Status == photos.PhotoPersonSuggested ||
		link.Status == photos.PhotoPersonRejected && strings.HasPrefix(link.DecidedBy, matcherName)
}

// undecidedOn answers a photo's links the check may ask about: not asked
// before, for a person with a confirmed face to compare. Faces merely
// suggested as a person agree with each other whoever they are, so a person
// with no confirmed face waits for one confirmed by hand.
func (c *photoChecker) undecidedOn(photoID string, askAgain bool) (undecided []photos.PhotoPerson, waiting int) {
	for _, link := range c.linksOfPhoto[photoID] {
		switch {
		case !mayStillBeAsked(link):
		case !askAgain && strings.Contains(link.Evidence, photoCheckMarker):
		case len(c.confirmedFaces[link.PersonID]) == 0:
			waiting++
		default:
			undecided = append(undecided, link)
		}
	}
	sort.SliceStable(undecided, func(i, j int) bool { return undecided[i].Confidence > undecided[j].Confidence })
	return undecided[:min(len(undecided), candidatesPerPhoto)], waiting
}

// photoQuestion is one photo with its candidates, ready to ask.
type photoQuestion struct {
	photoID    string
	numbered   []numberedFace
	candidates []photos.PhotoPerson
	prompt     string
	images     []msg.OneShotImage
}

// hidden is what an evaluation keeps from a question: the answer it already
// knows. The zero value hides nothing.
type hidden struct {
	linkID     string // a decided link shown as undecided
	strangerID string // a face a person marked as nobody they know, shown as undecided
	personID   string // the person whose name is cut from the description
}

// question builds one photo's question: the photo with its faces numbered,
// the undecided ones enlarged, what the archive knows about it, and each
// candidate with pictures of them.
func (c *photoChecker) question(ctx context.Context, photoID string, candidates []photos.PhotoPerson, hide hidden) (photoQuestion, error) {
	photo := c.photos[photoID]
	q := photoQuestion{photoID: photoID, candidates: candidates}
	picture, err := c.thumbnail(ctx, photoID)
	if err != nil {
		return q, err
	}
	candidateFace := map[string]bool{}
	for _, candidate := range candidates {
		candidateFace[candidate.FaceID] = true
	}
	q.numbered = numberFaces(c.facesOfPhoto[photoID], candidateFace)
	if err := q.addImage(numberedPhoto(picture, q.numbered)); err != nil {
		return q, err
	}
	confirmedAs := map[string]string{} // face id → person id
	for _, link := range c.linksOfPhoto[photoID] {
		if link.Status == photos.PhotoPersonConfirmed && link.FaceID != "" && link.ID != hide.linkID {
			confirmedAs[link.FaceID] = link.PersonID
		}
	}

	var prompt strings.Builder
	fmt.Fprintf(&prompt, "Image 1 is the photo, %s. ", takenPhrase(photo))
	tiles := c.undecidedFaces(picture, q.numbered, confirmedAs, candidateFace, hide)
	if len(tiles) > 0 {
		if err := q.addImage(sheet(tiles, faceTileHeight)); err != nil {
			return q, err
		}
		fmt.Fprintf(&prompt, "Image %d shows its undecided faces enlarged.", len(q.images))
	}
	prompt.WriteString("\n")
	if err := c.describeSettledFaces(ctx, &prompt, q.numbered, confirmedAs, hide); err != nil {
		return q, err
	}
	if err := c.describeRecords(ctx, &prompt, photo, hide); err != nil {
		return q, err
	}
	prompt.WriteString("\nCandidates:\n")
	for _, candidate := range candidates {
		if err := c.describeCandidate(ctx, &prompt, photo, candidate, &q, hide); err != nil {
			return q, err
		}
	}
	prompt.WriteString("\nWhich of these candidates are in the photo, and which box is each?")
	q.prompt = prompt.String()
	return q, nil
}

func (q *photoQuestion) addImage(picture image.Image) error {
	encoded, err := jpegImage(picture)
	if err != nil {
		return err
	}
	q.images = append(q.images, encoded)
	return nil
}

func widthOfFace(face photos.Face) float64 { return face.Box.Right - face.Box.Left }

// candidatesThenWidest puts the faces a candidate was proposed for first, and
// then the widest.
func candidatesThenWidest(faces []numberedFace, candidateFace map[string]bool) {
	sort.SliceStable(faces, func(i, j int) bool {
		a, b := faces[i].face, faces[j].face
		if candidateFace[a.ID] != candidateFace[b.ID] {
			return candidateFace[a.ID]
		}
		return widthOfFace(a) > widthOfFace(b)
	})
}

// numberFaces numbers a photo's faces from the left, leaving out the tiny
// ones and, on a crowded photo, all but the widest. A face a candidate was
// proposed for always gets a number.
func numberFaces(faces []photos.Face, candidateFace map[string]bool) []numberedFace {
	numbered := []numberedFace{}
	for _, face := range faces {
		if widthOfFace(face) >= smallestNumberedFace || candidateFace[face.ID] {
			numbered = append(numbered, numberedFace{len(numbered) + 1, face})
		}
	}
	if len(numbered) <= numberedFacesPerPhoto {
		return numbered
	}
	candidatesThenWidest(numbered, candidateFace)
	numbered = numbered[:numberedFacesPerPhoto]
	sort.SliceStable(numbered, func(i, j int) bool { return numbered[i].face.Box.Left < numbered[j].face.Box.Left })
	for index := range numbered {
		numbered[index].number = index + 1
	}
	return numbered
}

// undecidedFaces cuts out the numbered faces nobody is confirmed on.
func (c *photoChecker) undecidedFaces(picture image.Image, numbered []numberedFace, confirmedAs map[string]string, candidateFace map[string]bool, hide hidden) []tile {
	undecided := []numberedFace{}
	for _, each := range numbered {
		if confirmedAs[each.face.ID] == "" && !c.shownAsStranger(each.face.ID, hide) {
			undecided = append(undecided, each)
		}
	}
	candidatesThenWidest(undecided, candidateFace)
	tiles := []tile{}
	for _, each := range undecided[:min(len(undecided), facesCutPerPhoto)] {
		if face := faceCut(picture, each.face.Box); face != nil {
			tiles = append(tiles, tile{face, fmt.Sprintf("box %d", each.number)})
		}
	}
	return tiles
}

// shownAsStranger says whether a question tells the model that a face is of
// nobody the owner knows.
func (c *photoChecker) shownAsStranger(faceID string, hide hidden) bool {
	return c.strangers[faceID] && faceID != hide.strangerID
}

// describeSettledFaces says who the boxes already decided are.
func (c *photoChecker) describeSettledFaces(ctx context.Context, prompt *strings.Builder, numbered []numberedFace, confirmedAs map[string]string, hide hidden) error {
	for _, each := range numbered {
		switch {
		case confirmedAs[each.face.ID] != "":
			known, err := c.personByID(ctx, confirmedAs[each.face.ID])
			if err != nil {
				return err
			}
			fmt.Fprintf(prompt, "Box %d is already confirmed as %s.\n", each.number, known.DisplayName)
		case c.shownAsStranger(each.face.ID, hide):
			fmt.Fprintf(prompt, "The owner put box %d in a group of faces of nobody they know.\n", each.number)
		}
	}
	return nil
}

// describeRecords writes what the archive knows about a photo: its folder,
// the message it was sent in, its description and who was there that day.
func (c *photoChecker) describeRecords(ctx context.Context, prompt *strings.Builder, photo photos.Photo, hide hidden) error {
	prompt.WriteString("\nWhat the archive knows about it:\n")
	if photo.Folder != "" {
		fmt.Fprintf(prompt, "- Folder: %s\n", photo.Folder)
	}
	message, err := c.messages.messageOf(ctx, photo)
	if err != nil {
		return err
	}
	if message.sender != "" {
		fmt.Fprintf(prompt, "- Sent by %s\n", message.sender)
	}
	if message.caption != "" {
		fmt.Fprintf(prompt, "- Caption: %q\n", oneLine(message.caption, 300))
	}
	if len(message.around) > 0 {
		fmt.Fprintf(prompt, "- Messages around it: %s\n", strings.Join(message.around, " | "))
	}
	if description := describedFor(photo.Description, hide.personID); description != "" {
		fmt.Fprintf(prompt, "- An earlier description, whose names can be wrong: %s\n", oneLine(description, 600))
	}
	present := c.occasions.People(photo.ID)
	there := make([]string, 0, len(present))
	for personID := range present {
		there = append(there, personID)
	}
	sort.Slice(there, func(i, j int) bool {
		if present[there[i]] != present[there[j]] {
			return present[there[i]] > present[there[j]]
		}
		return there[i] < there[j]
	})
	named := []string{}
	for _, personID := range there[:min(len(there), 12)] {
		known, err := c.personByID(ctx, personID)
		if err != nil {
			return err
		}
		named = append(named, fmt.Sprintf("%s (%s)", known.DisplayName, countOf(present[personID], "photo")))
	}
	if len(named) > 0 {
		fmt.Fprintf(prompt, "- Confirmed on other photos taken within six hours: %s\n", strings.Join(named, ", "))
	}
	return nil
}

// describeCandidate writes one candidate's line and adds the picture of them.
func (c *photoChecker) describeCandidate(ctx context.Context, prompt *strings.Builder, photo photos.Photo, candidate photos.PhotoPerson,
	q *photoQuestion, hide hidden) error {
	known, err := c.personByID(ctx, candidate.PersonID)
	if err != nil {
		return err
	}
	fmt.Fprintf(prompt, "- %s, %s", known.ID, known.DisplayName)
	if known.ID == c.operator {
		prompt.WriteString(" (the archive's owner, often the one taking the photo)")
	}
	if age := ageAt(known.Birthday, photo.TakenAt); age != "" {
		fmt.Fprintf(prompt, ", %s when it was taken", age)
	}
	if known.HowMet != "" {
		fmt.Fprintf(prompt, "; how the owner knows them: %s", oneLine(known.HowMet, 160))
	}
	proposedFor := ""
	for _, each := range q.numbered {
		if each.face.ID == candidate.FaceID {
			proposedFor = fmt.Sprintf("; proposed for box %d", each.number)
		}
	}
	prompt.WriteString(proposedFor)
	if reason := reasonForPrompt(candidate.Evidence); reason != "" && candidate.ID != hide.linkID {
		fmt.Fprintf(prompt, ": %s", reason)
	}
	tiles := []tile{}
	for _, faceID := range c.sameDayFaces(photo.ID, candidate.PersonID) {
		figure, err := c.cutOf(ctx, faceID, figureCut)
		if err != nil {
			return err
		}
		if figure != nil {
			tiles = append(tiles, tile{figure, "same day"})
		}
	}
	for _, faceID := range c.knownFaces(photo, candidate) {
		face, err := c.cutOf(ctx, faceID, faceCut)
		if err != nil {
			return err
		}
		if face != nil {
			tiles = append(tiles, tile{face, yearOf(c.photos[c.faces[faceID].PhotoID])})
		}
	}
	if len(tiles) > 0 {
		if err := q.addImage(sheet(tiles, faceTileHeight)); err != nil {
			return err
		}
		fmt.Fprintf(prompt, " Image %d shows them.", len(q.images))
	}
	prompt.WriteString("\n")
	return nil
}

func (c *photoChecker) cutOf(ctx context.Context, faceID string, how func(image.Image, photos.FaceBox) image.Image) (image.Image, error) {
	face := c.faces[faceID]
	picture, err := c.thumbnail(ctx, face.PhotoID)
	if err != nil {
		return nil, err
	}
	return how(picture, face.Box), nil
}

// sameDayFaces picks the person's clearest faces on other photos of the same
// occasion, one a photo.
func (c *photoChecker) sameDayFaces(photoID, personID string) []string {
	faces := []string{}
	for _, faceID := range c.occasions.Faces(photoID, personID) {
		if _, known := c.faces[faceID]; known {
			faces = append(faces, faceID)
		}
	}
	faces = faces[:min(len(faces), 8)]
	sort.SliceStable(faces, func(i, j int) bool { return c.widthOf(faces[i]) > c.widthOf(faces[j]) })
	return faces[:min(len(faces), sameDayFigures)]
}

func (c *photoChecker) widthOf(faceID string) float64 { return widthOfFace(c.faces[faceID]) }

// knownFaces picks confirmed faces of a candidate from other photos: the two
// most like the face in question, so the model sees them at that age and
// angle, and then clear ones closest in time.
func (c *photoChecker) knownFaces(photo photos.Photo, candidate photos.PhotoPerson) []string {
	var clear, all []string
	for _, faceID := range c.confirmedFaces[candidate.PersonID] {
		face := c.faces[faceID]
		if face.PhotoID == photo.ID {
			continue
		}
		all = append(all, faceID)
		if face.Box.Right-face.Box.Left >= 2*minimumFaceWidthToMatch && face.DetectionScore >= minimumDetectionScoreToMatch {
			clear = append(clear, faceID)
		}
	}
	if len(clear) == 0 {
		clear = all
	}
	chosen := []string{}
	take := func(ranked []string, count int) {
		for _, faceID := range ranked {
			if count == 0 || len(chosen) >= knownFacesPerPerson {
				return
			}
			samePhoto := slices.ContainsFunc(chosen, func(other string) bool { return c.faces[other].PhotoID == c.faces[faceID].PhotoID })
			if !samePhoto {
				chosen = append(chosen, faceID)
				count--
			}
		}
	}
	if wanted, known := c.embeddings[candidate.FaceID]; known {
		ranked := append([]string(nil), clear...)
		sort.SliceStable(ranked, func(i, j int) bool {
			return peoplematching.Similarity(wanted, c.embeddings[ranked[i]]) > peoplematching.Similarity(wanted, c.embeddings[ranked[j]])
		})
		take(ranked, 2)
	}
	ranked := append([]string(nil), clear...)
	sort.SliceStable(ranked, func(i, j int) bool {
		return abs(c.photos[c.faces[ranked[i]].PhotoID].TakenAt-photo.TakenAt) < abs(c.photos[c.faces[ranked[j]].PhotoID].TakenAt-photo.TakenAt)
	})
	take(ranked, knownFacesPerPerson)
	return chosen
}

func (c *photoChecker) personByID(ctx context.Context, id string) (person, error) {
	c.mutex.Lock()
	known, cached := c.persons[id]
	c.mutex.Unlock()
	if cached {
		return known, nil
	}
	if err := c.web.GetJSON(ctx, c.peopleURL+"/persons/"+url.PathEscape(id), nil, &known); err != nil {
		return person{}, fmt.Errorf("people-store %s: %w", id, err)
	}
	c.mutex.Lock()
	c.persons[id] = known
	c.mutex.Unlock()
	return known, nil
}

func (c *photoChecker) thumbnail(ctx context.Context, photoID string) (image.Image, error) {
	c.mutex.Lock()
	cached, seen := c.thumbnails[photoID]
	c.mutex.Unlock()
	if seen {
		return cached, nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.storeURL+"/photos/"+url.PathEscape(photoID)+"/thumbnail", nil)
	if err != nil {
		return nil, err
	}
	response, err := c.web.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("thumbnail of %s: %d", photoID, response.StatusCode)
	}
	decoded, err := jpeg.Decode(response.Body)
	if err != nil {
		return nil, fmt.Errorf("thumbnail of %s: %w", photoID, err)
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if len(c.thumbnails) > 150 {
		c.thumbnails = map[string]image.Image{}
	}
	c.thumbnails[photoID] = decoded
	return decoded, nil
}

// photoAnswer is the model's answer about one candidate.
type photoAnswer struct {
	PersonID   string  `json:"person_id"`
	InPhoto    string  `json:"in_photo"`
	Face       int     `json:"face"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
}

// ask puts a question to the model and answers what it said about each
// candidate, by person id, and which model answered.
func (c *photoChecker) ask(ctx context.Context, q photoQuestion) (map[string]photoAnswer, string, error) {
	reply, err := askByRole(ctx, c.web, c.bridgeURL, msg.OneShotRequest{Prompt: q.prompt, SystemPrompt: photoCheckSystemPrompt, ModelRole: c.role,
		Caller: photoCheckerName, Schema: json.RawMessage(photoCheckSchema), Images: q.images})
	if err != nil {
		return nil, "", err
	}
	var parsed struct {
		People []photoAnswer `json:"people"`
	}
	if err := json.Unmarshal(reply.Parsed, &parsed); err != nil {
		return nil, "", fmt.Errorf("the model's answer is not the one asked for: %w (%s)", err, reply.Parsed)
	}
	answers := map[string]photoAnswer{}
	for _, answer := range parsed.People {
		answers[answer.PersonID] = answer
	}
	return answers, reply.Model, nil
}

// askByRole is one POST /oneshot: a call to the model a model-store role
// names, routed by the server.
func askByRole(ctx context.Context, web photocontext.Client, bridgeURL string, request msg.OneShotRequest) (msg.OneShotResponse, error) {
	var reply msg.OneShotResponse
	status, answer, err := web.PostJSON(ctx, bridgeURL+"/oneshot", request)
	if err != nil {
		return reply, err
	}
	if status != http.StatusOK {
		return reply, fmt.Errorf("POST /oneshot (role %s): %d %s", request.ModelRole, status, bytes.TrimSpace(answer))
	}
	return reply, json.Unmarshal(answer, &reply)
}

// settle turns the model's answer about one candidate into what to write on
// the link: a status when the answer is sure enough and nothing contradicts
// it, and otherwise "" for one that stays suggested, with the reason why.
func (c *photoChecker) settle(q photoQuestion, link photos.PhotoPerson, answer photoAnswer, sureEnough float64) (status, faceID, held string) {
	faceID = link.FaceID
	switch answer.InPhoto {
	case "no":
		if answer.Confidence < sureEnough {
			return "", faceID, ""
		}
		return photos.PhotoPersonRejected, faceID, ""
	case "yes":
	default:
		return "", faceID, ""
	}
	faceID = ""
	for _, each := range q.numbered {
		if each.number == answer.Face {
			faceID = each.face.ID
		}
	}
	if answer.Confidence < sureEnough {
		return "", link.FaceID, ""
	}
	if faceID == "" {
		return photos.PhotoPersonConfirmed, "", ""
	}
	if c.strangers[faceID] {
		return "", link.FaceID, "that face is in a group marked as nobody known"
	}
	for _, other := range c.linksOfPhoto[q.photoID] {
		if other.FaceID == faceID && other.PersonID != link.PersonID && other.Status == photos.PhotoPersonConfirmed {
			return "", link.FaceID, "that face is confirmed as someone else"
		}
	}
	face := c.faces[faceID]
	clear := face.Box.Right-face.Box.Left >= minimumFaceWidthToMatch && face.DetectionScore >= minimumDetectionScoreToMatch
	if clear && c.closeness(faceID, link.PersonID) < contradictingSimilarity {
		return "", link.FaceID, "the face matcher finds that face unlike theirs"
	}
	return photos.PhotoPersonConfirmed, faceID, ""
}

// closeness is how alike a face and a person's confirmed faces on other
// photos are: the mean of the three closest.
func (c *photoChecker) closeness(faceID, personID string) float64 {
	known := []peoplematching.Face{}
	for _, each := range c.confirmedFaces[personID] {
		if c.faces[each].PhotoID != c.faces[faceID].PhotoID {
			known = append(known, peoplematching.Face{ID: each, Embedding: c.embeddings[each]})
		}
	}
	scores := peoplematching.ScorePeople(peoplematching.Face{ID: faceID, Embedding: c.embeddings[faceID]}, map[string][]peoplematching.Face{personID: known})
	if len(scores) == 0 {
		return 0
	}
	return scores[0].Similarity
}

// checkPhotos asks the model about up to options.ModelCheck photos holding
// suggestions, the surest suggestions first, a few at a time, and writes what
// it settles. With EvaluateModelCheck it asks about links whose answer is
// already known instead, and writes nothing.
func checkPhotos(ctx context.Context, web photocontext.Client, config matcherConfig, options MatchPeopleOptions) error {
	checker, err := newPhotoChecker(ctx, web, config, options)
	if err != nil {
		return err
	}
	if options.EvaluateModelCheck {
		return checker.evaluate(ctx, options)
	}
	queue, waiting := checker.photosToAskAbout(options.AskAgain)
	left := max(0, len(queue)-options.ModelCheck)
	queue = queue[:len(queue)-left]
	run := &photoCheckRun{photoChecker: checker, sureEnough: options.SureEnough, dryRun: options.DryRun, outcome: map[string]int{}}
	err = inParallel(ctx, len(queue), options.ModelCheckParallel, checker.web.Diagnostics, func(ctx context.Context, index int) error {
		return run.check(ctx, queue[index])
	})
	fmt.Fprintf(checker.output, "photo check: asked about %d photos; confirmed %d people, rejected %d, left %d suggested and %d rejected as they were; %d wait for a first confirmed face; %d photos left for another run\n",
		run.outcome["photos"], run.outcome[photos.PhotoPersonConfirmed], run.outcome[photos.PhotoPersonRejected], run.outcome["left suggested"], run.outcome["left rejected"], waiting, left)
	return err
}

// photoToAsk is a photo with the links the check may ask about.
type photoToAsk struct {
	photoID    string
	candidates []photos.PhotoPerson
}

// photosToAskAbout answers the photos holding undecided people, the surest
// suggestions first, and how many links wait for a first confirmed face.
func (c *photoChecker) photosToAskAbout(askAgain bool) (queue []photoToAsk, waiting int) {
	for photoID := range c.linksOfPhoto {
		if slices.Contains(c.photos[photoID].Tags, privateDocumentTag) {
			continue
		}
		undecided, waits := c.undecidedOn(photoID, askAgain)
		waiting += waits
		if len(undecided) > 0 {
			queue = append(queue, photoToAsk{photoID, undecided})
		}
	}
	sort.Slice(queue, func(i, j int) bool {
		if queue[i].candidates[0].Confidence != queue[j].candidates[0].Confidence {
			return queue[i].candidates[0].Confidence > queue[j].candidates[0].Confidence
		}
		return queue[i].photoID < queue[j].photoID
	})
	return queue, waiting
}

// photoCheckRun is one pass of the check, several photos at a time.
type photoCheckRun struct {
	*photoChecker
	sureEnough float64
	dryRun     bool

	tally   sync.Mutex
	outcome map[string]int
}

func (run *photoCheckRun) count(what string) {
	run.tally.Lock()
	defer run.tally.Unlock()
	run.outcome[what]++
}

// check asks about one photo and writes what the answer settles.
func (run *photoCheckRun) check(ctx context.Context, each photoToAsk) error {
	q, err := run.question(ctx, each.photoID, each.candidates, hidden{})
	if err != nil {
		return fmt.Errorf("%s: %w", each.photoID, err)
	}
	answers, model, err := run.ask(ctx, q)
	if err != nil {
		return modelCallError{fmt.Errorf("%s: %w", each.photoID, err)}
	}
	run.count("photos")
	for _, link := range each.candidates {
		answer, given := answers[link.PersonID]
		if !given {
			answer = photoAnswer{InPhoto: "cannot_tell", Reason: "the model left them out of its answer."}
		}
		if err := run.write(ctx, q, link, answer, model); err != nil {
			return err
		}
	}
	return nil
}

// write puts the answer about one candidate on their link.
func (run *photoCheckRun) write(ctx context.Context, q photoQuestion, link photos.PhotoPerson, answer photoAnswer, model string) error {
	status, faceID, held := run.settle(q, link, answer, run.sureEnough)
	evidence := evidenceWith(link.Evidence, model, answer, held)
	change := photos.PhotoPersonDecision{Evidence: &evidence}
	decidedBy := fmt.Sprintf("%s: %s looked at the whole photo", photoCheckerName, model)
	what := "left " + link.Status
	if status != "" && status != link.Status {
		change.Status, change.DecidedBy, change.FaceID, what = &status, &decidedBy, &faceID, status
	}
	run.count(what)
	if run.dryRun {
		fmt.Fprintf(run.output, "%s %s %s: %s; %s at %.2f (%s)\n", link.ID, link.PhotoID, link.PersonID, what, answer.InPhoto, answer.Confidence, answer.Reason)
		return nil
	}
	if status == photos.PhotoPersonConfirmed && faceID != "" && faceID != link.FaceID && link.Status == photos.PhotoPersonSuggested {
		// The model found them in another box. A proposal, unlike a PATCH, is
		// refused for a face they were rejected on.
		return run.proposeOnAnotherFace(ctx, link, photos.PhotoPersonProposal{PhotoID: link.PhotoID, PersonID: link.PersonID, FaceID: faceID,
			Status: status, Confidence: answer.Confidence, Evidence: evidence, ProposedBy: link.ProposedBy, DecidedBy: decidedBy})
	}
	return patchLink(ctx, run.web, run.storeURL, link.ID, change)
}

// proposeOnAnotherFace confirms a suggested link on another face than the one
// suggested. When photo-store refuses, since a person said that face is not
// them, the link stays suggested with the answer in its evidence.
func (c *photoChecker) proposeOnAnotherFace(ctx context.Context, link photos.PhotoPerson, proposal photos.PhotoPersonProposal) error {
	status, body, err := c.web.PostJSON(ctx, c.storeURL+"/photo-people", proposal)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return fmt.Errorf("POST /photo-people %s %s: %d %s", proposal.PhotoID, proposal.PersonID, status, bytes.TrimSpace(body))
	}
	var answered photos.PhotoPerson
	if err := json.Unmarshal(body, &answered); err != nil {
		return err
	}
	if answered.Status == photos.PhotoPersonConfirmed {
		return nil
	}
	evidence := proposal.Evidence + " Left for a person to decide: they were rejected on that face before."
	return patchLink(ctx, c.web, c.storeURL, link.ID, photos.PhotoPersonDecision{Evidence: &evidence})
}

// modelCallError is a failed model call, which skips one photo; any other
// failure stops the run.
type modelCallError struct{ error }

func (e modelCallError) Unwrap() error { return e.error }

// inParallel runs work for each index, up to parallel at once. A failed model
// call (an overloaded model, a passing limit) is reported and skipped; five
// in a row mean the route is down and stop the run, and any other error stops
// it at once.
func inParallel(ctx context.Context, count, parallel int, diagnostics io.Writer, work func(ctx context.Context, index int) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mutex sync.Mutex
	var stopped error
	failedInARow := 0
	next := 0
	var workers sync.WaitGroup
	for range max(1, parallel) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for {
				mutex.Lock()
				if stopped != nil || next >= count || ctx.Err() != nil {
					mutex.Unlock()
					return
				}
				index := next
				next++
				mutex.Unlock()
				err := work(ctx, index)
				mutex.Lock()
				var failedCall modelCallError
				switch {
				case stopped != nil:
				case err == nil:
					failedInARow = 0
				case errors.As(err, &failedCall) && ctx.Err() == nil:
					fmt.Fprintf(diagnostics, "%s: %v\n", photoCheckerName, err)
					if failedInARow++; failedInARow >= 5 {
						stopped = fmt.Errorf("five model calls failed in a row; the last: %w", err)
						cancel()
					}
				default:
					stopped = err
					cancel()
				}
				mutex.Unlock()
			}
		}()
	}
	workers.Wait()
	if stopped != nil {
		return stopped
	}
	return ctx.Err()
}

// evidenceWith adds the photo check's answer to a link's evidence, in place
// of any earlier model's.
func evidenceWith(evidence, model string, answer photoAnswer, held string) string {
	said := map[string]string{"yes": "they are in it", "no": "they are not in it"}[answer.InPhoto]
	if said == "" {
		said = "it cannot tell"
	}
	text := fmt.Sprintf("%s %s %s says %s", withoutModelAnswers(evidence), photoCheckMarker, model, said)
	if answer.InPhoto == "yes" || answer.InPhoto == "no" {
		text += fmt.Sprintf(" (%.0f%% sure)", 100*answer.Confidence)
	}
	text += ": " + strings.TrimSpace(answer.Reason)
	if held != "" {
		text += " Left for a person to decide: " + held + "."
	}
	return strings.TrimSpace(text)
}

// withoutModelAnswers is a link's evidence up to the first model's answer.
func withoutModelAnswers(evidence string) string {
	for _, marker := range []string{photoCheckMarker, faceOnlyCheckMarker} {
		evidence, _, _ = strings.Cut(evidence, marker)
	}
	return strings.TrimSpace(evidence)
}

// markdownToPlain drops the ref chips from markdown, leaving their text.
func markdownToPlain(markdown string) string {
	return markdownChip.ReplaceAllString(markdown, "$1")
}

var markdownChip = regexp.MustCompile(`\[([^\]]*)\]\(ref:[^)]*\)`)

var similarityInEvidence = regexp.MustCompile(` ?\(similarity [0-9.]+\)`)

// reasonForPrompt is why a link was proposed, for the prompt: plain text with
// no earlier model's answer and no similarity score, which a model reads as a
// verdict of its own.
func reasonForPrompt(evidence string) string {
	return similarityInEvidence.ReplaceAllString(markdownToPlain(withoutModelAnswers(evidence)), "")
}

// describedFor is a photo's description for the prompt, with one person's
// chip replaced by "someone" when an evaluation hides them.
func describedFor(description, hidePersonID string) string {
	if hidePersonID != "" {
		description = regexp.MustCompile(`\[[^\]]*\]\(ref:`+regexp.QuoteMeta(hidePersonID)+`\)`).ReplaceAllString(description, "someone")
	}
	return markdownToPlain(description)
}

func takenPhrase(photo photos.Photo) string {
	if photo.TakenAt == 0 {
		return "with no known date"
	}
	return "dated " + time.Unix(photo.TakenAt, 0).UTC().Format("2006-01-02 15:04") + " UTC (from " + strings.ReplaceAll(photo.DateSource, "_", " ") + ")"
}

func yearOf(photo photos.Photo) string {
	if photo.TakenAt == 0 {
		return "undated"
	}
	return time.Unix(photo.TakenAt, 0).UTC().Format("2006")
}

// ageAt is how old someone born on birthday was at a time, "" when either is
// not known. people-store keeps a birthday whose year is not known without
// one.
func ageAt(birthday string, at int64) string {
	born, err := time.Parse("2006-01-02", birthday)
	if err != nil || at == 0 || born.Year() < 1850 {
		return ""
	}
	taken := time.Unix(at, 0).UTC()
	age := taken.Year() - born.Year()
	if taken.YearDay() < born.YearDay() {
		age--
	}
	if age < 0 {
		return ""
	}
	return fmt.Sprintf("aged %d", age)
}

// patchLink sends one PATCH /photo-people/{id}.
func patchLink(ctx context.Context, web photocontext.Client, storeURL, id string, change photos.PhotoPersonDecision) error {
	body, err := json.Marshal(change)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPatch, storeURL+"/photo-people/"+url.PathEscape(id), bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := web.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		answer, err := io.ReadAll(response.Body)
		return errors.Join(fmt.Errorf("PATCH /photo-people/%s: %d %s", id, response.StatusCode, bytes.TrimSpace(answer)), err)
	}
	return nil
}
