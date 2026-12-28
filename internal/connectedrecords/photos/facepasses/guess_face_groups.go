package facepasses

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/messagecitation"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/photocontext"
	"github.com/kayushkin/llm-bridge/msg"
)

// guesserName is the caller GuessFaceGroups names on its model calls.
const guesserName = "photo-guess-face-groups"

// Limits on what one question shows a model.
const (
	groupFacesShown       = 8
	wholePhotosShown      = 3
	candidatesWithFaces   = 6
	photosDescribed       = 14
	photosReadForContext  = 60
	candidatesListed      = 10
	messagesAroundAPhoto  = 6
	messageWindowMillis   = 20 * 60 * 1000
	wholePhotoLongestSide = 768
)

const guessSchema = `{"type":"object","properties":{` +
	`"person_id":{"type":"string","description":"a candidate's person id, or empty when none of them fits"},` +
	`"confidence":{"type":"number","description":"0 to 1: how likely the answer is right"},` +
	`"one_person":{"type":"boolean","description":"false when the faces are clearly more than one person"},` +
	`"reason":{"type":"string","description":"two to four sentences: the evidence, and when person_id is empty, who it might be"}},` +
	`"required":["person_id","confidence","one_person","reason"]}`

const systemPrompt = `You help the owner of a private photo archive work out who someone is. ` +
	`A face-recognition model grouped the faces you are shown as one person. You also see a few whole photos they ` +
	`come from, with that person inside a red box, and what the archive knows about the photos: where each was ` +
	`posted or sent and by whom, who was in that chat, the caption and messages sent around it, and a description. ` +
	`Candidates are people in the owner's contacts, each with an id, a name, and how many of the group's photos ` +
	`their context names them on; some come with a face already confirmed as them. ` +
	`Lean on the context: a person who posts photos of an event is often not in them, a small private chat names ` +
	`its few members, a caption or reply may name who is shown, and the setting, era and company say a lot. ` +
	`Compare with a candidate's confirmed face when there is one, allowing for age, hair, glasses and beards. The owner's own rejections are facts: a matcher once mistook a stranger for a contact from chat context alone, and the owner rejected it. ` +
	`Answer with a candidate's id only when the evidence points to them; otherwise leave person_id empty and say ` +
	`who it might be, for example a chat member the archive has no person for. Say one_person false when the ` +
	`faces are clearly several people. Be calibrated: a confidence of 0.9 should be right nine times in ten.`

const contextOnlySystemPrompt = `You help the owner of a private photo archive keep its records straight. ` +
	`A face-recognition model grouped one person's appearances across the owner's photos. You see a few of those ` +
	`photos, that person inside a red box, and what the archive's own records say about the photos: where each was ` +
	`posted or sent and by whom, who was in that chat, the caption and messages sent around it, and a description ` +
	`written earlier. Candidates are people in the owner's contacts, each with an id, a name, and how many of the ` +
	`photos their records name them on: their chats, or a description of the photo that links them. Do not judge by facial features: decide from the records and the scene ` +
	`which candidate the records point to as the boxed person — a caption or description naming who is shown, the ` +
	`few members of a private chat, a recurring role such as the bride at a wedding, the sender of selfies. A person ` +
	`who posts photos of an event is often not in them. When the records point to nobody, leave person_id empty and ` +
	`say who it might be. Say one_person false when the boxed people are clearly different people. Be calibrated: ` +
	`a confidence of 0.9 should be right nine times in ten.`

// guesserConfig is where the guesser reads and writes.
type guesserConfig struct {
	storeURL, bridgeURL, modelStoreURL, peopleURL, messageStoreURL string
	multichatURL, multichatToken                                   string
	sources                                                        photocontext.Sources
}

type guesser struct {
	web      photocontext.Client
	config   guesserConfig
	reader   *photocontext.Reader
	operator string
	links    []photos.PhotoPerson
	photos   map[string]photos.Photo
	persons  *personReader
	messages *messageReader
	// contextOnly are roles asked without faces to compare.
	contextOnly map[string]bool
	mutex       sync.Mutex
}

type person struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	HowMet      string `json:"how_met"`
	Birthday    string `json:"birthday"`
}

// GuessFaceGroups asks models that can see who each open face group is, and
// keeps each answer as a guess on the group for a person to decide. A guess
// leans on context first: who posted each photo or was in the small chat it
// was sent in, the caption and the messages sent around it, the photo's
// description, and the people a matcher already suggested on its faces. The
// model sees a sample of the group's faces, a few whole photos with the face
// boxed, and a confirmed face of each candidate who has one; a model in
// ContextOnlyModelRoles sees no faces to compare.
//
// The model of each role in ModelRoles answers on its own, so two models that
// agree are worth more than one. It is called through llm-bridge-server's
// POST /oneshot. A group is asked again when it gained faces after the
// model's last guess, when a role moves to another model, or with AskAgain.
// Five failed model calls in a row stop the run.
func GuessFaceGroups(ctx context.Context, options GuessFaceGroupsOptions) error {
	if err := checkPlumbing(options.HTTPClient, options.Output, options.DiagnosticOutput); err != nil {
		return err
	}
	if options.Operator == "" {
		return fmt.Errorf("-operator is required: the person_ id whose photos these are")
	}
	config := guesserConfig{storeURL: trimURL(options.PhotoStoreURL),
		bridgeURL:     trimURL(options.BridgeURL),
		modelStoreURL: trimURL(options.ModelStoreURL), peopleURL: trimURL(options.PeopleStoreURL),
		messageStoreURL: trimURL(options.MessageStoreURL),
		multichatURL:    trimURL(options.MultichatURL), multichatToken: options.MultichatToken,
		sources: photocontext.Sources{MultichatURL: trimURL(options.MultichatURL), MultichatToken: options.MultichatToken,
			JournalURL: trimURL(options.JournalStoreURL), PeopleURL: trimURL(options.PeopleStoreURL),
			Messages: messagecitation.Store{Base: options.MessageStoreURL, Client: options.HTTPClient}}}
	contextOnly := map[string]bool{}
	for _, role := range options.ContextOnlyModelRoles {
		contextOnly[role] = true
	}
	web := newClient(options.HTTPClient, options.DiagnosticOutput)
	return guessFaceGroups(ctx, web, options.Output, config, options.Operator, options.ModelRoles, contextOnly, options.AskAgain, options.Limit, options.GroupID, options.DryRun)
}

// modelsOf answers the model each role names in model-store, which signs its
// guesses.
func modelsOf(ctx context.Context, web photocontext.Client, config guesserConfig, roles []string) (map[string]string, error) {
	var assigned struct {
		Roles map[string]string `json:"roles"`
	}
	if err := web.GetJSON(ctx, config.modelStoreURL+"/api/roles", nil, &assigned); err != nil {
		return nil, fmt.Errorf("model-store roles: %w", err)
	}
	named := map[string]string{}
	for _, role := range roles {
		if assigned.Roles[role] == "" {
			return nil, fmt.Errorf("model-store names no model for the role %q", role)
		}
		named[role] = assigned.Roles[role]
	}
	return named, nil
}

func guessFaceGroups(ctx context.Context, web photocontext.Client, output io.Writer, config guesserConfig, operator string, roles []string, contextOnly map[string]bool, askAgain bool, limit int, onlyGroup string, dryRun bool) error {
	modelOf, err := modelsOf(ctx, web, config, roles)
	if err != nil {
		return err
	}
	reader, err := photocontext.NewReader(ctx, web, config.sources, operator)
	if err != nil {
		return err
	}
	links, err := photocontext.LoadLinks(ctx, web, config.storeURL)
	if err != nil {
		return err
	}
	photoList, err := photocontext.LoadPhotos(ctx, web, config.storeURL)
	if err != nil {
		return err
	}
	g := &guesser{web: web, config: config, reader: reader, operator: operator, links: links,
		photos: map[string]photos.Photo{}, persons: newPersonReader(web, config.peopleURL),
		messages: newMessageReader(web, config.messageStoreURL, config.multichatURL, config.multichatToken), contextOnly: contextOnly}
	for _, photo := range photoList {
		g.photos[photo.ID] = photo
	}
	var groups []photos.FaceGroup
	if onlyGroup != "" {
		groups = []photos.FaceGroup{{ID: onlyGroup}}
	} else if err := web.GetJSON(ctx, fmt.Sprintf("%s/face-groups?status=open&limit=%d", config.storeURL, 1000), nil, &groups); err != nil {
		return fmt.Errorf("open face groups: %w", err)
	}
	run := &guessRun{guesser: g, output: output, roles: roles, modelOf: modelOf, askAgain: askAgain, dryRun: dryRun}
	for _, listed := range groups {
		if run.asked >= limit {
			break
		}
		if err := run.guessGroup(ctx, listed.ID); err != nil {
			return err
		}
	}
	fmt.Fprintf(output, "asked about %d groups; wrote %d guesses\n", run.asked, run.written)
	return nil
}

// guessRun is one pass over the open groups.
type guessRun struct {
	*guesser
	output           io.Writer
	roles            []string
	modelOf          map[string]string // role → model id
	askAgain, dryRun bool

	asked, written, failedInARow int
}

// guessGroup asks each role's model who a group is, unless it answered since
// the group last changed, and keeps the answers as guesses.
func (run *guessRun) guessGroup(ctx context.Context, groupID string) error {
	var group photos.FaceGroup
	if err := run.web.GetJSON(ctx, run.config.storeURL+"/face-groups/"+url.PathEscape(groupID), nil, &group); err != nil {
		return fmt.Errorf("face group %s: %w", groupID, err)
	}
	waiting := []string{}
	for _, role := range run.roles {
		if run.askAgain || !answeredSinceLastChange(group, run.modelOf[role]) {
			waiting = append(waiting, role)
		}
	}
	if len(waiting) == 0 {
		return nil
	}
	run.asked++
	questions := map[bool]question{}
	for _, role := range waiting {
		withFaces := !run.contextOnly[role]
		if _, built := questions[withFaces]; built {
			continue
		}
		built, err := run.question(ctx, group, withFaces)
		if err != nil {
			return fmt.Errorf("%s: %w", group.ID, err)
		}
		questions[withFaces] = built
	}
	answers := make(chan roleAnswer, len(waiting))
	for _, role := range waiting {
		go func(role string) {
			guess, err := run.ask(ctx, role, questions[!run.contextOnly[role]])
			answers <- roleAnswer{role, guess, err}
		}(role)
	}
	for range waiting {
		if err := run.keep(ctx, group, <-answers); err != nil {
			// The other answers still drain into the buffered channel.
			return err
		}
	}
	return nil
}

// roleAnswer is what one role's model said about a group.
type roleAnswer struct {
	role  string
	guess photos.FaceGroupGuessProposal
	err   error
}

// keep writes one model's answer to its group. A failed call is reported and
// passed over until five fail in a row.
func (run *guessRun) keep(ctx context.Context, group photos.FaceGroup, answer roleAnswer) error {
	if answer.err != nil {
		if ctx.Err() != nil {
			// The run was stopped, not the model.
			return ctx.Err()
		}
		fmt.Fprintf(run.web.Diagnostics, "%s: %s asking %s: %v\n", guesserName, group.ID, answer.role, answer.err)
		run.failedInARow++
		if run.failedInARow >= 5 {
			return fmt.Errorf("five model calls failed in a row; the last: %w", answer.err)
		}
		return nil
	}
	run.failedInARow = 0
	fmt.Fprintf(run.output, "%s (%d photos): %s says %q at %.2f: %s\n", group.ID, group.PhotoCount, answer.guess.ProposedBy, answer.guess.PersonID, answer.guess.Confidence, firstLine(answer.guess.Evidence))
	if run.dryRun {
		return nil
	}
	status, body, err := run.web.PostJSON(ctx, run.config.storeURL+"/face-groups/"+url.PathEscape(group.ID)+"/guesses", answer.guess)
	if err != nil {
		return err
	}
	if status != http.StatusCreated {
		return fmt.Errorf("POST guess on %s: %d %s", group.ID, status, bytes.TrimSpace(body))
	}
	run.written++
	return nil
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	if len(line) > 160 {
		line = line[:160] + "…"
	}
	return line
}

// answeredSinceLastChange says whether the model guessed after the group
// last gained faces.
func answeredSinceLastChange(group photos.FaceGroup, model string) bool {
	for _, guess := range group.Guesses {
		if guess.ProposedBy == model && guess.CreatedAt >= group.UpdatedAt {
			return true
		}
	}
	return false
}

// question is everything one group's prompt shows, the same for each model.
type question struct {
	groupID    string
	prompt     string
	images     []msg.OneShotImage
	candidates map[string]bool
	tally      string
	withFaces  bool
}

// personReader reads people-store's records, each once.
type personReader struct {
	web       photocontext.Client
	peopleURL string

	mutex sync.Mutex
	known map[string]person
}

func newPersonReader(web photocontext.Client, peopleURL string) *personReader {
	return &personReader{web: web, peopleURL: peopleURL, known: map[string]person{}}
}

func (r *personReader) byID(ctx context.Context, id string) (person, error) {
	r.mutex.Lock()
	known, cached := r.known[id]
	r.mutex.Unlock()
	if cached {
		return known, nil
	}
	if err := r.web.GetJSON(ctx, r.peopleURL+"/persons/"+url.PathEscape(id), nil, &known); err != nil {
		return person{}, fmt.Errorf("people-store %s: %w", id, err)
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.known[id] = known
	return known, nil
}

// nameRead is the name of a person already read, empty when they were not.
func (r *personReader) nameRead(id string) string {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.known[id].DisplayName
}

// spread picks up to count items evenly from a list.
func spread[T any](items []T, count int) []T {
	if len(items) <= count {
		return items
	}
	picked := make([]T, 0, count)
	for index := 0; index < count; index++ {
		picked = append(picked, items[index*len(items)/count])
	}
	return picked
}

// question builds one group's prompt. withFaces shows the group's faces and
// candidates' confirmed faces and asks for a comparison; without, the model
// sees only the whole photos, the person boxed, and judges from the records.
func (g *guesser) question(ctx context.Context, group photos.FaceGroup, withFaces bool) (question, error) {
	q := question{groupID: group.ID, candidates: map[string]bool{}, withFaces: withFaces}
	memberPhotos := map[string]bool{}
	memberFaces := map[string]bool{}
	byTime := append([]photos.FaceGroupMember(nil), group.Members...)
	sort.SliceStable(byTime, func(i, j int) bool { return byTime[i].TakenAt < byTime[j].TakenAt })
	for _, member := range group.Members {
		memberPhotos[member.PhotoID] = true
		memberFaces[member.FaceID] = true
	}

	// Who the context of each photo names, counted over the group.
	named := map[string]int{}
	reasons := map[string][]string{}
	readPhotos := spread(byTime, photosReadForContext)
	for _, member := range readPhotos {
		photo, known := g.photos[member.PhotoID]
		if !known {
			continue
		}
		people, err := g.reader.PeopleOf(ctx, photo)
		if err != nil {
			return question{}, err
		}
		for personID, reason := range people {
			named[personID]++
			if len(reasons[personID]) < 2 {
				reasons[personID] = append(reasons[personID], reason)
			}
		}
	}
	// People a photo's description links ([Alice](ref:person_…)): whoever
	// described it knew who was there.
	described := map[string]int{}
	for _, member := range readPhotos {
		seen := map[string]bool{}
		for _, match := range personReference.FindAllStringSubmatch(g.photos[member.PhotoID].Description, -1) {
			if !seen[match[1]] {
				seen[match[1]] = true
				described[match[1]]++
			}
		}
	}
	suggested := map[string]int{}
	// rejected counts the group's photos on which a person said someone is
	// not there: a decision the models must not argue with.
	rejected := map[string]int{}
	for _, link := range g.links {
		if memberFaces[link.FaceID] && link.Status == photos.PhotoPersonSuggested {
			suggested[link.PersonID]++
		}
		if memberPhotos[link.PhotoID] && link.Status == photos.PhotoPersonRejected {
			rejected[link.PersonID]++
		}
	}
	scores := map[string]int{}
	for personID, count := range named {
		scores[personID] += 2 * count
	}
	for personID, count := range suggested {
		scores[personID] += count
	}
	for personID, count := range described {
		scores[personID] += 2 * count
	}
	for personID, count := range rejected {
		if _, candidate := scores[personID]; candidate {
			scores[personID] -= 3 * count
		}
	}
	ranked := make([]string, 0, len(scores))
	for personID := range scores {
		ranked = append(ranked, personID)
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if scores[ranked[i]] != scores[ranked[j]] {
			return scores[ranked[i]] > scores[ranked[j]]
		}
		return ranked[i] < ranked[j]
	})
	if len(ranked) > candidatesListed {
		ranked = ranked[:candidatesListed]
	}
	confirmedFace := map[string]string{}
	for _, link := range g.links {
		if link.Status == photos.PhotoPersonConfirmed && link.FaceID != "" && !memberPhotos[link.PhotoID] && confirmedFace[link.PersonID] == "" {
			confirmedFace[link.PersonID] = link.FaceID
		}
	}

	var prompt strings.Builder
	images := []msg.OneShotImage{}
	addImage := func(data []byte) {
		images = append(images, msg.OneShotImage{MediaType: "image/jpeg", DataBase64: base64.StdEncoding.EncodeToString(data)})
	}
	fmt.Fprintf(&prompt, "Face group %s: %d faces on %d photos, taken %s to %s.\n\n", group.ID, group.FaceCount, group.PhotoCount,
		dateOf(group.FirstTakenAt), dateOf(group.LastTakenAt))

	if withFaces {
		fmt.Fprintf(&prompt, "Images 1 to %d are faces from the group.\n", min(groupFacesShown, len(group.SampleFaceIDs)))
		for _, faceID := range spread(group.SampleFaceIDs, groupFacesShown) {
			data, err := g.get(ctx, g.config.storeURL+"/faces/"+url.PathEscape(faceID)+"/image")
			if err != nil {
				return question{}, err
			}
			addImage(data)
		}
	}
	wholeStart := len(images) + 1
	wholeMembers := spread(byTime, wholePhotosShown)
	for _, member := range wholeMembers {
		data, err := g.boxedPhoto(ctx, member)
		if err != nil {
			return question{}, err
		}
		addImage(data)
	}
	fmt.Fprintf(&prompt, "Images %d to %d are whole photos from the group, the person in the red box: ", wholeStart, len(images))
	for index, member := range wholeMembers {
		if index > 0 {
			prompt.WriteString(", ")
		}
		fmt.Fprintf(&prompt, "%s (%s)", member.PhotoID, dateOf(member.TakenAt))
	}
	prompt.WriteString(".\n\nCandidates:\n")
	shownFaces := 0
	operatorListed := false
	for _, personID := range append(ranked, g.operator) {
		if personID == g.operator {
			if operatorListed {
				continue
			}
			operatorListed = true
		}
		known, err := g.persons.byID(ctx, personID)
		if err != nil {
			return question{}, err
		}
		q.candidates[personID] = true
		fmt.Fprintf(&prompt, "- %s, %s", personID, known.DisplayName)
		if personID == g.operator {
			prompt.WriteString(" (the archive's owner; in many photos, often as the one taking them)")
		}
		if known.HowMet != "" {
			fmt.Fprintf(&prompt, "; how the owner knows them: %s", oneLine(known.HowMet, 160))
		}
		if named[personID] > 0 {
			fmt.Fprintf(&prompt, "; the context names them on %d of the %d photos read", named[personID], len(readPhotos))
		}
		if described[personID] > 0 {
			fmt.Fprintf(&prompt, "; the description names them on %d of the %d photos read", described[personID], len(readPhotos))
		}
		if suggested[personID] > 0 {
			fmt.Fprintf(&prompt, "; a face matcher suggested them for %d of the group's faces", suggested[personID])
		}
		if rejected[personID] > 0 {
			fmt.Fprintf(&prompt, "; the owner said %d of these photos do not show them, or that a face on them is not them", rejected[personID])
		}
		if faceID := confirmedFace[personID]; withFaces && faceID != "" && shownFaces < candidatesWithFaces {
			data, err := g.get(ctx, g.config.storeURL+"/faces/"+url.PathEscape(faceID)+"/image")
			if err != nil {
				return question{}, err
			}
			addImage(data)
			shownFaces++
			fmt.Fprintf(&prompt, "; image %d is a face confirmed as them", len(images))
		}
		prompt.WriteString("\n")
	}

	prompt.WriteString("\nThe photos and what was said around them:\n")
	unknownPosters := map[string]int{}
	for _, member := range spread(byTime, photosDescribed) {
		photo := g.photos[member.PhotoID]
		message, err := g.messages.messageOf(ctx, photo)
		if err != nil {
			return question{}, err
		}
		fmt.Fprintf(&prompt, "- %s, %s, in %s", photo.ID, dateOf(photo.TakenAt), photo.Folder)
		if message.sender != "" {
			fmt.Fprintf(&prompt, "; sent by %s", message.sender)
			if !strings.Contains(message.sender, "person_") {
				unknownPosters[message.sender]++
			}
		}
		if photo.Description != "" {
			fmt.Fprintf(&prompt, "; description: %s", oneLine(photo.Description, 300))
		}
		if message.caption != "" {
			fmt.Fprintf(&prompt, "; caption: %q", oneLine(message.caption, 300))
		}
		if len(message.around) > 0 {
			fmt.Fprintf(&prompt, "; messages around it: %s", strings.Join(message.around, " | "))
		}
		prompt.WriteString("\n")
	}
	if len(unknownPosters) > 0 {
		prompt.WriteString("\nSenders with no person in the owner's contacts: ")
		first := true
		for sender, count := range unknownPosters {
			if !first {
				prompt.WriteString(", ")
			}
			first = false
			fmt.Fprintf(&prompt, "%s (%d photos)", sender, count)
		}
		prompt.WriteString(".\n")
	}
	if withFaces {
		prompt.WriteString("\nWho is the person in this group?")
	} else {
		prompt.WriteString("\nWhich candidate do these records say is the person in the red box, if any?")
	}
	q.prompt, q.images = prompt.String(), images

	var tally []string
	for _, personID := range ranked {
		if named[personID] > 0 {
			tally = append(tally, fmt.Sprintf("[%s](ref:%s)'s chats on %d of %d photos read", g.persons.nameRead(personID), personID, named[personID], len(readPhotos)))
		}
		if described[personID] > 0 {
			tally = append(tally, fmt.Sprintf("[%s](ref:%s) in the description of %d", g.persons.nameRead(personID), personID, described[personID]))
		}
		if rejected[personID] > 0 {
			tally = append(tally, fmt.Sprintf("[%s](ref:%s) rejected by the owner on %d", g.persons.nameRead(personID), personID, rejected[personID]))
		}
	}
	q.tally = strings.Join(tally, "; ")
	return q, nil
}

func oneLine(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > limit {
		text = text[:limit] + "…"
	}
	return text
}

func dateOf(epoch int64) string {
	if epoch == 0 {
		return "an unknown date"
	}
	return time.Unix(epoch, 0).UTC().Format("2006-01-02")
}

func (g *guesser) get(ctx context.Context, target string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	response, err := g.web.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %d", target, response.StatusCode)
	}
	return body, nil
}

// boxedPhoto is a member's whole photo, shrunk to wholePhotoLongestSide,
// with a red box around the member's face.
func (g *guesser) boxedPhoto(ctx context.Context, member photos.FaceGroupMember) ([]byte, error) {
	data, err := g.get(ctx, g.config.storeURL+"/photos/"+url.PathEscape(member.PhotoID)+"/thumbnail")
	if err != nil {
		return nil, err
	}
	decoded, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("thumbnail of %s: %w", member.PhotoID, err)
	}
	var face photos.Face
	var faces []photos.Face
	if err := g.web.GetJSON(ctx, g.config.storeURL+"/photos/"+url.PathEscape(member.PhotoID)+"/faces", nil, &faces); err != nil {
		return nil, err
	}
	for _, each := range faces {
		if each.ID == member.FaceID {
			face = each
		}
	}
	bounds := decoded.Bounds()
	scale := float64(wholePhotoLongestSide) / float64(max(bounds.Dx(), bounds.Dy()))
	if scale > 1 {
		scale = 1
	}
	width, height := int(float64(bounds.Dx())*scale), int(float64(bounds.Dy())*scale)
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			canvas.Set(x, y, decoded.At(bounds.Min.X+int(float64(x)/scale), bounds.Min.Y+int(float64(y)/scale)))
		}
	}
	if face.ID != "" {
		red := image.NewUniform(color.RGBA{255, 0, 0, 255})
		left, top := int(face.Box.Left*float64(width)), int(face.Box.Top*float64(height))
		right, bottom := int(face.Box.Right*float64(width)), int(face.Box.Bottom*float64(height))
		thickness := max(2, width/200)
		for _, edge := range []image.Rectangle{
			image.Rect(left, top, right, top+thickness), image.Rect(left, bottom-thickness, right, bottom),
			image.Rect(left, top, left+thickness, bottom), image.Rect(right-thickness, top, right, bottom),
		} {
			draw.Draw(canvas, edge.Intersect(canvas.Bounds()), red, image.Point{}, draw.Src)
		}
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, canvas, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return encoded.Bytes(), nil
}

// ask puts one group's question to a role's model and turns its answer into a
// guess.
func (g *guesser) ask(ctx context.Context, role string, q question) (photos.FaceGroupGuessProposal, error) {
	system := systemPrompt
	if !q.withFaces {
		system = contextOnlySystemPrompt
	}
	reply, err := askByRole(ctx, g.web, g.config.bridgeURL, msg.OneShotRequest{Prompt: q.prompt, SystemPrompt: system, ModelRole: role, Caller: guesserName,
		Schema: json.RawMessage(guessSchema), Images: q.images})
	if err != nil {
		return photos.FaceGroupGuessProposal{}, err
	}
	var parsed struct {
		PersonID   string  `json:"person_id"`
		Confidence float64 `json:"confidence"`
		OnePerson  bool    `json:"one_person"`
		Reason     string  `json:"reason"`
	}
	if err := json.Unmarshal(reply.Parsed, &parsed); err != nil {
		return photos.FaceGroupGuessProposal{}, fmt.Errorf("the answer is not the guess asked for: %w (%s)", err, reply.Parsed)
	}
	evidence := strings.TrimSpace(parsed.Reason)
	if parsed.PersonID != "" && !q.candidates[parsed.PersonID] {
		evidence = fmt.Sprintf("%s\n\nIt named %s, who was not a candidate, so the guess is left empty.", evidence, parsed.PersonID)
		parsed.PersonID = ""
	}
	if !parsed.OnePerson {
		evidence = "**It thinks these faces are more than one person.** " + evidence
	}
	if q.tally != "" {
		evidence += "\n\nContext: " + q.tally + "."
	}
	return photos.FaceGroupGuessProposal{PersonID: parsed.PersonID, Confidence: min(max(parsed.Confidence, 0), 1),
		Evidence: evidence, ProposedBy: reply.Model}, nil
}
