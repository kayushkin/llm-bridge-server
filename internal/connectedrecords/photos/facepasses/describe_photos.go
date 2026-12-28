package facepasses

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/photocontext"
	"github.com/kayushkin/llm-bridge/msg"
)

// photoDescriberName signs the descriptions DescribePhotos writes, before the
// model's id.
const photoDescriberName = "photo-describe"

// photosPerDescribeCall is how many photos one model call describes. Photos
// sent together are often of one event, and describe each other.
const photosPerDescribeCall = 6

// photoTag is a tag DescribePhotos may give a photo, with what earns it. Who
// is in a photo is never a tag: the links in photo_people say that.
type photoTag struct{ name, meaning string }

// photoTags is every tag a model may choose. privateDocumentTag is not here:
// the model answers that question on its own, and the pass adds the tag.
var photoTags = []photoTag{
	{"people", "people are what the photo is about"},
	{"selfie", "taken by someone in it, or in a mirror"},
	{"group", "three or more people posing or gathered"},
	{"family", "the owner's relatives, when the facts say so"},
	{"friends", "the owner's friends, when the facts say so"},
	{"party", "a party, wedding, concert or celebration"},
	{"trip", "away from home: travel, sights, hikes, hotels"},
	{"beach", "a beach or the sea"},
	{"snow", "snow, skiing"},
	{"home", "inside or around someone's home"},
	{"work", "a workplace or a job"},
	{"school", "school, college, graduation"},
	{"car", "a vehicle is what it is about, or it is taken from one"},
	{"pet", "an animal someone keeps"},
	{"food", "food or drink is what it is about"},
	{"shopping", "something for sale, a parcel, a product"},
	{"art", "a drawing, a painting, a craft, a design"},
	{"game", "a video, board or card game"},
	{"meme", "a joke picture passed around"},
	{"screenshot", "a capture of a screen"},
	{"text", "mostly words to read"},
	{"document", "a paper, form, card, label or sign photographed to keep"},
}

func photoTagNames() []string {
	names := make([]string, 0, len(photoTags))
	for _, tag := range photoTags {
		names = append(names, tag.name)
	}
	return names
}

const describeSystemPrompt = `You catalog a private photo archive for its owner. For each image you write what it shows and pick its tags.` + "\n\n" +
	`description: one or two plain sentences, at most 240 characters. Say what is in the picture, where it is when the picture or the facts show it, ` +
	`and the occasion when the messages plainly speak of this photo; a chat is often about something else. Leave out the date and the chat, which the archive keeps, ` +
	`and never open with "A photo of". Name a person only when the facts list them as confirmed in it, copying the link given for them exactly. ` +
	`Never say or guess who anyone else is, the sender included: write "a man in a cap".` + "\n\n" +
	`tags: every tag that fits, and none when none does.` + "\n\n" +
	`private_document: true when someone holding this picture could read off it what its owner keeps to themselves: an identity paper or card, a bank, tax, ` +
	`medical, insurance, legal or pay record, a password, an access code or key, or where someone lives. When a paper of those kinds may be legible, answer true. ` +
	`Answer false for everything else, even when it looks official: a work email or screen with none of those, a business card, an invitation, a menu, a poster, ` +
	`a map or ride with no home on it, a game, a chat, and papers or mail that only lie about in a picture of something else. The description of a private document ` +
	`says only what kind of paper it is, and never a number, a name or an address from it.`

// describeSchema is the answer DescribePhotos asks for, with the tags it may
// hold.
func describeSchema() (json.RawMessage, error) {
	tags, err := json.Marshal(photoTagNames())
	if err != nil {
		return nil, err
	}
	return json.RawMessage(`{"type":"object","required":["photos"],"properties":{"photos":{"type":"array","items":{
		"type":"object","required":["image","description","tags","private_document"],"properties":{
			"image":{"type":"integer","description":"the image's number"},
			"description":{"type":"string"},
			"tags":{"type":"array","items":{"type":"string","enum":` + string(tags) + `}},
			"private_document":{"type":"boolean"}}}}}}`), nil
}

// photoDescription is the model's answer about one photo.
type photoDescription struct {
	Image           int      `json:"image"`
	Description     string   `json:"description"`
	Tags            []string `json:"tags"`
	PrivateDocument bool     `json:"private_document"`
}

// DescribePhotos writes a description and tags on each photo that has no
// description, the newest first, and tags private papers private-document so
// that no other pass links people to them or shows them to a model. It leaves
// a photo already tagged private-document alone, keeps every tag a photo has,
// and names only people the links confirm.
func DescribePhotos(ctx context.Context, options DescribePhotosOptions) error {
	if err := checkPlumbing(options.HTTPClient, options.Output, options.DiagnosticOutput); err != nil {
		return err
	}
	web := newClient(options.HTTPClient, options.DiagnosticOutput)
	schema, err := describeSchema()
	if err != nil {
		return err
	}
	d := &photoDescriber{web: web, output: options.Output, storeURL: trimURL(options.PhotoStoreURL), bridgeURL: trimURL(options.BridgeURL),
		role: options.ModelRole, dryRun: options.DryRun, schema: schema, persons: newPersonReader(web, trimURL(options.PeopleStoreURL)),
		messages:  newMessageReader(web, trimURL(options.MessageStoreURL), trimURL(options.MultichatURL), options.MultichatToken),
		confirmed: map[string][]photos.PhotoPerson{}}
	storedPhotos, err := photocontext.LoadPhotos(ctx, web, d.storeURL)
	if err != nil {
		return err
	}
	links, err := photocontext.LoadLinks(ctx, web, d.storeURL)
	if err != nil {
		return err
	}
	for _, link := range links {
		if link.Status == photos.PhotoPersonConfirmed {
			d.confirmed[link.PhotoID] = append(d.confirmed[link.PhotoID], link)
		}
	}
	queue := photosToDescribe(storedPhotos, options.PhotoIDs)
	left := max(0, len(queue)-options.Limit)
	batches := slices.Collect(slices.Chunk(queue[:len(queue)-left], photosPerDescribeCall))
	err = inParallel(ctx, photoDescriberName, len(batches), options.Parallel, web.Diagnostics, func(ctx context.Context, index int) error {
		return d.describe(ctx, batches[index])
	})
	fmt.Fprintf(options.Output, "described %d photos, %d of them private documents; %d photos left for another run\n", d.described, d.private, left)
	return err
}

// photosToDescribe answers the photos with no description, the newest first,
// or the ones named. A photo tagged private-document is never among them.
func photosToDescribe(storedPhotos []photos.Photo, named []string) []photos.Photo {
	queue := []photos.Photo{}
	for _, photo := range storedPhotos {
		wanted := photo.Description == ""
		if len(named) > 0 {
			wanted = slices.Contains(named, photo.ID)
		}
		if wanted && !slices.Contains(photo.Tags, privateDocumentTag) {
			queue = append(queue, photo)
		}
	}
	sort.SliceStable(queue, func(i, j int) bool { return queue[i].TakenAt > queue[j].TakenAt })
	return queue
}

type photoDescriber struct {
	web                       photocontext.Client
	output                    io.Writer
	storeURL, bridgeURL, role string
	dryRun                    bool
	schema                    json.RawMessage
	persons                   *personReader
	messages                  *messageReader
	confirmed                 map[string][]photos.PhotoPerson // photo id → confirmed links

	tally              sync.Mutex
	described, private int
}

// describe asks about one batch of photos and writes the answers. A photo the
// model leaves out of its answer waits for the next run.
func (d *photoDescriber) describe(ctx context.Context, batch []photos.Photo) error {
	var prompt strings.Builder
	images := make([]msg.OneShotImage, 0, len(batch))
	for index, photo := range batch {
		picture, err := fetchThumbnail(ctx, d.web, d.storeURL, photo.ID)
		if err != nil {
			return err
		}
		encoded, err := jpegImage(picture)
		if err != nil {
			return err
		}
		images = append(images, encoded)
		if err := d.writeFacts(ctx, &prompt, index+1, photo); err != nil {
			return fmt.Errorf("%s: %w", photo.ID, err)
		}
	}
	prompt.WriteString("\nThe tags:\n")
	for _, tag := range photoTags {
		fmt.Fprintf(&prompt, "- %s: %s\n", tag.name, tag.meaning)
	}
	fmt.Fprintf(&prompt, "\nDescribe each of the %d images.", len(batch))
	reply, err := askByRole(ctx, d.web, d.bridgeURL, msg.OneShotRequest{Prompt: prompt.String(), SystemPrompt: describeSystemPrompt,
		ModelRole: d.role, Caller: photoDescriberName, Schema: d.schema, Images: images})
	if err != nil {
		return modelCallError{fmt.Errorf("%s and %d more: %w", batch[0].ID, len(batch)-1, err)}
	}
	var answer struct {
		Photos []photoDescription `json:"photos"`
	}
	if err := json.Unmarshal(reply.Parsed, &answer); err != nil {
		return modelCallError{fmt.Errorf("the model's answer is not the one asked for: %w (%s)", err, reply.Parsed)}
	}
	for _, each := range answer.Photos {
		if each.Image < 1 || each.Image > len(batch) || strings.TrimSpace(each.Description) == "" {
			fmt.Fprintf(d.web.Diagnostics, "%s: %s answered about image %d of %d: %q; left undescribed\n", photoDescriberName, reply.Model, each.Image, len(batch), each.Description)
			continue
		}
		if err := d.write(ctx, batch[each.Image-1], each, reply.Model); err != nil {
			return err
		}
	}
	return nil
}

// writeFacts writes what the archive knows about one photo.
func (d *photoDescriber) writeFacts(ctx context.Context, prompt *strings.Builder, number int, photo photos.Photo) error {
	fmt.Fprintf(prompt, "Image %d, %s", number, takenPhrase(photo))
	if photo.Folder != "" {
		fmt.Fprintf(prompt, "; folder %s", photo.Folder)
	}
	message, err := d.messages.messageOf(ctx, photo)
	if err != nil {
		return err
	}
	if message.sender != "" {
		fmt.Fprintf(prompt, "; sent by %s", message.sender)
	}
	if message.caption != "" {
		fmt.Fprintf(prompt, "; caption %q", oneLine(message.caption, 300))
	}
	if len(message.around) > 0 {
		fmt.Fprintf(prompt, "; messages around it: %s", strings.Join(message.around, " | "))
	}
	named := []string{}
	for _, link := range d.confirmed[photo.ID] {
		known, err := d.persons.byID(ctx, link.PersonID)
		if err != nil {
			return err
		}
		named = append(named, fmt.Sprintf("[%s](ref:%s)", known.DisplayName, known.ID))
	}
	if len(named) > 0 {
		fmt.Fprintf(prompt, "; confirmed in it: %s", strings.Join(named, ", "))
	}
	prompt.WriteString("\n")
	return nil
}

// personLink finds a person chip and its text.
var personLink = regexp.MustCompile(`\[[^\]]*\]\(ref:(person_[0-9]{6,})\)`)

// describedAs is what to write for an answer: chips only for people the links
// confirm, and nothing off a private paper.
func describedAs(answer photoDescription, confirmed []photos.PhotoPerson) string {
	description := strings.TrimSpace(answer.Description)
	if answer.PrivateDocument && strings.ContainsAny(description, "0123456789") {
		return "A private document."
	}
	return personLink.ReplaceAllStringFunc(description, func(chip string) string {
		personID := personLink.FindStringSubmatch(chip)[1]
		if slices.ContainsFunc(confirmed, func(link photos.PhotoPerson) bool { return link.PersonID == personID }) {
			return chip
		}
		return "someone"
	})
}

// write puts a description and tags on a photo, keeping the tags it has.
func (d *photoDescriber) write(ctx context.Context, photo photos.Photo, answer photoDescription, model string) error {
	tags := append([]string{}, photo.Tags...)
	chosen := answer.Tags
	if answer.PrivateDocument {
		chosen = append([]string{privateDocumentTag}, chosen...)
	}
	for _, tag := range chosen {
		if !slices.Contains(tags, tag) && (tag == privateDocumentTag || slices.Contains(photoTagNames(), tag)) {
			tags = append(tags, tag)
		}
	}
	description, describedBy := describedAs(answer, d.confirmed[photo.ID]), photoDescriberName+": "+model
	if d.dryRun {
		fmt.Fprintf(d.output, "%s %v: %s\n", photo.ID, tags, description)
	} else if err := patchPhoto(ctx, d.web, d.storeURL, photo.ID, photos.PhotoPatch{Description: &description, DescribedBy: &describedBy, Tags: &tags}); err != nil {
		return err
	}
	d.tally.Lock()
	defer d.tally.Unlock()
	d.described++
	if answer.PrivateDocument {
		d.private++
	}
	return nil
}

func patchPhoto(ctx context.Context, web photocontext.Client, storeURL, id string, change photos.PhotoPatch) error {
	return patchRecord(ctx, web, storeURL+"/photos/"+url.PathEscape(id), change)
}

// patchRecord sends one PATCH and reports any answer but 200.
func patchRecord(ctx context.Context, web photocontext.Client, target string, change any) error {
	body, err := json.Marshal(change)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPatch, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := web.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		return fmt.Errorf("PATCH %s: %w", target, err)
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("PATCH %s: %d %s", target, response.StatusCode, bytes.TrimSpace(answer))
	}
	return nil
}
