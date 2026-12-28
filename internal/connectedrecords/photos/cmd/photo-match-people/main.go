// Command photo-match-people proposes who is in each photo. It reads every
// face photo-store holds, the people already confirmed on photos, and each
// photo's context — the chat a photo was sent in (multichat's room members,
// or the sender in a big channel) and the people a transcript citing it links
// — and writes links through POST /photo-people:
//
//   - confirmed, when a face is close to a person's confirmed faces, clearly
//     closer than to anyone else, and the context names that person;
//   - suggested, when a face is close but the context does not name them, or
//     when a face recurs across one person's chat photos (how a person with
//     no confirmed photo gets a first set).
//
// It never changes a confirmed or rejected link; photo-store refuses that.
// -seed-person with -seed-photos confirms, on photos a person said they are
// in, the face that recurs across them, so matching has a start.
// facepasses.MatchPeople does the work; this command reads its flags and
// settings and runs it.
//
// photo-store, journal-store, message-store, people-store, multichat and the
// model calls all answer inside llm-bridge-server, reached through
// recordsaccess's three settings: LLM_BRIDGE_URL,
// LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN and LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID
// (whose photos these are).
//
//	LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN=… LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID=principal_000001 photo-match-people -operator person_000001 -dry-run
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/facepasses"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/recordsaccess"
)

const commandName = "photo-match-people"

func main() {
	options := facepasses.DefaultMatchPeopleOptions()
	flag.StringVar(&options.Operator, "operator", options.Operator, "the person_ id whose photos these are, who is in every chat")
	flag.StringVar(&options.SeedPerson, "seed-person", options.SeedPerson, "a person_ id to confirm on -seed-photos")
	seedPhotos := flag.String("seed-photos", "", "comma-separated photo ids the -seed-person said they are in")
	flag.StringVar(&options.SeedDecidedBy, "seed-decided-by", options.SeedDecidedBy, "who said so, recorded as decided_by")
	flag.StringVar(&options.FaceModel, "model", options.FaceModel, "the face model whose faces to match")
	flag.BoolVar(&options.DryRun, "dry-run", options.DryRun, "decide and report, write nothing")
	flag.IntVar(&options.ModelCheck, "model-check", options.ModelCheck, "show a model that can see up to this many photos with suggestions after matching, confirming or rejecting them; 0 = none")
	flag.StringVar(&options.ModelCheckRole, "model-role", options.ModelCheckRole, "the model-store role the photo check asks; its models must see images")
	flag.IntVar(&options.ModelCheckParallel, "parallel", options.ModelCheckParallel, "how many photos the photo check asks about at once")
	flag.Float64Var(&options.SureEnough, "sure-enough", options.SureEnough, "how sure the model must be, 0 to 1, for its answer to settle a suggestion")
	flag.BoolVar(&options.AskAgain, "ask-again", options.AskAgain, "ask about suggestions the photo check already answered as well")
	flag.BoolVar(&options.EvaluateModelCheck, "evaluate-model-check", options.EvaluateModelCheck, "ask about -model-check links a person already decided, with the decision hidden, report how often the model is right, and write nothing")
	flag.Parse()
	access, err := photos.OpenCommandAccess(commandName)
	if err != nil {
		fail(err)
	}
	options.SeedPhotoIDs = strings.Split(*seedPhotos, ",")
	multichat := access.Multichat()
	options.MultichatURL, options.MultichatToken = multichat.MultichatURL, multichat.Token
	options.PhotoStoreURL = access.StoreURL(recordsaccess.PhotosPath)
	options.JournalStoreURL = access.StoreURL(recordsaccess.JournalPath)
	options.MessageStoreURL = access.StoreURL(recordsaccess.MessagesPath)
	options.PeopleStoreURL = access.StoreURL(recordsaccess.PeoplePath)
	options.BridgeURL = access.BridgeURL
	options.Output, options.DiagnosticOutput = os.Stdout, os.Stderr
	if err := facepasses.MatchPeople(context.Background(), options); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "%s: %v\n", commandName, err)
	os.Exit(1)
}
