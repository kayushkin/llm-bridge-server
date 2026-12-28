// Command photo-describe writes what each photo without a description shows,
// tags it, and marks private papers private-document. It asks the model of
// the photo-describer role through llm-bridge-server's POST /oneshot, a few
// photos a call, with the chat message each was sent in. photo-store,
// people-store, message-store, multichat and the model calls all answer
// inside llm-bridge-server, reached through recordsaccess's three settings:
// LLM_BRIDGE_URL, LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN and
// LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID (whose photos these are).
// facepasses.DescribePhotos does the work; this command reads its flags and
// settings and runs it.
//
//	LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN=… LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID=principal_000001 photo-describe -limit 60
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/facepasses"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/recordsaccess"
)

const commandName = "photo-describe"

func main() {
	options := facepasses.DefaultDescribePhotosOptions()
	flag.StringVar(&options.ModelRole, "model-role", options.ModelRole, "the model-store role to ask; its models must see images")
	flag.IntVar(&options.Limit, "limit", options.Limit, "describe at most this many photos, the newest first")
	flag.IntVar(&options.Parallel, "parallel", options.Parallel, "how many model calls to make at once")
	photoIDs := flag.String("photos", "", "comma-separated photo ids to describe, whether or not they have a description")
	flag.BoolVar(&options.DryRun, "dry-run", options.DryRun, "ask and print, write nothing")
	flag.Parse()
	access, err := photos.OpenCommandAccess(commandName)
	if err != nil {
		fail(err)
	}
	options.PhotoIDs = facepasses.SplitList(*photoIDs)
	options.BridgeURL = access.BridgeURL
	options.PhotoStoreURL = access.StoreURL(recordsaccess.PhotosPath)
	options.PeopleStoreURL = access.StoreURL(recordsaccess.PeoplePath)
	options.MessageStoreURL = access.StoreURL(recordsaccess.MessagesPath)
	multichat := access.Multichat()
	options.MultichatURL, options.MultichatToken = multichat.MultichatURL, multichat.Token
	options.Output, options.DiagnosticOutput = os.Stdout, os.Stderr
	if err := facepasses.DescribePhotos(context.Background(), options); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "%s: %v\n", commandName, err)
	os.Exit(1)
}
