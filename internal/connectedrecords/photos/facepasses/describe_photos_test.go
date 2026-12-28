package facepasses

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos"
)

func TestDescribePhotosDescribesNewPhotosAndMarksPrivatePapers(t *testing.T) {
	services := newFakeServices(t)
	storedPhotos := []photos.Photo{
		{ID: "photo_000001", TakenAt: 100, Folder: "Camera", Tags: []string{"kept"}},
		{ID: "photo_000002", TakenAt: 300},
		{ID: "photo_000003", TakenAt: 200},
		{ID: "photo_000004", TakenAt: 400, Description: "A lake."},
		{ID: "photo_000005", TakenAt: 500, Tags: []string{privateDocumentTag}},
		{ID: "photo_000006", TakenAt: 50},
	}
	photoRoutes := map[string]http.HandlerFunc{
		"GET /photos": answerJSON(storedPhotos),
		"GET /photo-people": answerJSON([]photos.PhotoPerson{
			{ID: "photo_person_000001", PhotoID: "photo_000001", PersonID: "person_000001", Status: photos.PhotoPersonConfirmed},
			{ID: "photo_person_000002", PhotoID: "photo_000001", PersonID: "person_000002", Status: photos.PhotoPersonSuggested},
		}),
	}
	thumbnail := testJPEG(t)
	for _, id := range []string{"photo_000001", "photo_000002", "photo_000003"} {
		photoRoutes["GET /photos/"+id+"/thumbnail"] = answerBytes(thumbnail)
		photoRoutes["PATCH /photos/"+id] = answerJSON(map[string]string{"id": id})
	}
	bridgeURL := services.serve(map[string]http.HandlerFunc{"POST /oneshot": func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ModelRole string            `json:"model_role"`
			Prompt    string            `json:"prompt"`
			Images    []json.RawMessage `json:"images"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if request.ModelRole != "test-role" || len(request.Images) != 3 {
			t.Errorf("asked %q about %d images, want test-role about 3", request.ModelRole, len(request.Images))
		}
		if !strings.Contains(request.Prompt, "[Alice](ref:person_000001)") || strings.Contains(request.Prompt, "person_000002") {
			t.Errorf("the prompt names other people than those confirmed:\n%s", request.Prompt)
		}
		answerJSON(map[string]any{"model": "test-model", "parsed": map[string]any{"photos": []photoDescription{
			{Image: 1, Description: "A bank letter for account 4471.", Tags: []string{"document"}, PrivateDocument: true},
			{Image: 2, Description: "A dog on a couch.", Tags: []string{"pet", "home", "invented"}},
			{Image: 3, Description: "[Alice](ref:person_000001) and [Bob](ref:person_000002) by a lake.", Tags: []string{"people"}},
			{Image: 9, Description: "No such image."},
		}}})(w, r)
	}})

	transport := &countingTransport{}
	var output, diagnostics bytes.Buffer
	options := DefaultDescribePhotosOptions()
	options.ModelRole, options.Limit = "test-role", 3
	options.PhotoStoreURL, options.BridgeURL = services.serve(photoRoutes), bridgeURL
	options.PeopleStoreURL = services.serve(map[string]http.HandlerFunc{
		"GET /persons/person_000001": answerJSON(map[string]string{"id": "person_000001", "display_name": "Alice"}),
	})
	options.HTTPClient = &http.Client{Transport: transport}
	options.Output, options.DiagnosticOutput = &output, &diagnostics
	if err := DescribePhotos(context.Background(), options); err != nil {
		t.Fatalf("DescribePhotos: %v\ndiagnostics:\n%s", err, diagnostics.String())
	}
	for id, want := range map[string]struct {
		description string
		tags        []string
	}{
		"photo_000002": {"A private document.", []string{privateDocumentTag, "document"}},
		"photo_000003": {"A dog on a couch.", []string{"pet", "home"}},
		"photo_000001": {"[Alice](ref:person_000001) and someone by a lake.", []string{"kept", "people"}},
	} {
		writes := services.writesTo(http.MethodPatch, "/photos/"+id)
		if len(writes) != 1 {
			t.Fatalf("%s was written %d times, want once", id, len(writes))
		}
		var change photos.PhotoPatch
		if err := json.Unmarshal(writes[0].body, &change); err != nil {
			t.Fatal(err)
		}
		if *change.Description != want.description || !slices.Equal(*change.Tags, want.tags) || *change.DescribedBy != "photo-describe: test-model" {
			t.Errorf("%s = %q %v by %q, want %q %v", id, *change.Description, *change.Tags, *change.DescribedBy, want.description, want.tags)
		}
	}
	if want := "described 3 photos, 1 of them private documents; 1 photos left for another run\n"; output.String() != want {
		t.Errorf("output = %q, want %q", output.String(), want)
	}
	if !strings.Contains(diagnostics.String(), "image 9 of 3") {
		t.Errorf("diagnostics = %q, want the image nobody sent named", diagnostics.String())
	}
	checkEveryRequestWentThroughTheClient(t, transport, services)
}
