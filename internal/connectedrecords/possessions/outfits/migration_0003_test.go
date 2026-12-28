package outfits

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/possessions"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/possessions/possessionstest"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/possessions/review"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// The link check runs on a database at the version before the migration, so
// what is put back is what the check really undid.
func TestTheLinkMigrationPutsBackEveryLinkTheOwnerHasNotRuledOn(t *testing.T) {
	ctx := context.Background()
	module, err := possessions.Module()
	if err != nil {
		t.Fatal(err)
	}
	older := module
	older.Migrations = module.Migrations[:2]
	database := postgrestest.NewDatabase(t, older)
	root, _ := possessionstest.NewRootOver(t, database, older, possessionstest.FortyPhotos())
	records, err := root.NarrowedToOwner(ctx, possessionstest.TestOwner)
	if err != nil {
		t.Fatal(err)
	}
	store := storeOver(records)
	scripted := &possessionstest.ScriptedModels{Answers: map[string]any{}, Respond: matchByLabel(nil)}
	reviewer := auditReviewer(t, store, scripted, nil)
	first := readOutfit(t, reviewer, scripted, "photo_000001", top("hoodie", "hoodie"))
	hoodieID := pieceOf(t, store, first, "hoodie")
	scripted.Respond = matchByLabel(map[string]string{"hoodie": hoodieID})
	undone := readOutfit(t, reviewer, scripted, "photo_000002", top("hoodie", "hoodie"), cap("cap"))
	readOutfit(t, reviewer, scripted, "photo_000003", top("hoodie", "hoodie"))
	ruledOn := readOutfit(t, reviewer, scripted, "photo_000004", top("hoodie", "hoodie"))
	linked := mustSighting(t, store, undone.Sightings[0].ID)

	said := func(label, answer string) map[string]any {
		return map[string]any{"crop": label, "answer": answer, "reason": "too dark", "other_possession_ids": []string{}}
	}
	scripted.Respond = linkAnswers(hoodieID, map[string][]map[string]any{
		"first":  {said("C1", "different_piece"), said("C2", "different_piece"), said("C3", "different_piece")},
		"second": {said("C1", "different_piece"), said("C2", "same_piece"), said("C3", "different_piece")},
	})
	run, err := reviewer.CheckWearableLinks(ctx, possessionstest.TestOwner, nil)
	if err != nil || run.Counts["unlinked"] != 2 || run.Counts["asked"] != 1 {
		t.Fatalf("run = %+v, %v", run, err)
	}
	questionAbout := func(sightingID string) review.OwnerQuestion {
		t.Helper()
		for _, action := range run.Actions {
			if slices.Contains(action.Records, sightingID) {
				question, err := store.GetQuestion(action.QuestionID)
				if err != nil {
					t.Fatal(err)
				}
				return question
			}
		}
		t.Fatalf("nothing was asked about %s", sightingID)
		return review.OwnerQuestion{}
	}
	choose(t, reviewer, questionAbout(ruledOn.Sightings[0].ID).ID, 0)

	db := database.Open(older)
	db.SetMaxOpenConns(1)
	if _, err := postgresstorage.Migrate(ctx, db, module); err != nil {
		t.Fatal(err)
	}
	var seen int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sightings`).Scan(&seen); err != nil || seen != 0 {
		t.Fatalf("with no owner set the migrated table shows %d rows, %v; its policies must be forced again", seen, err)
	}

	if ids := possessionPhotoIDs(t, store, hoodieID); strings.Join(ids, ",") != "photo_000001,photo_000002,photo_000003" {
		t.Fatalf("photo 2 should be linked again, and photo 4 stay as the owner said: %v", ids)
	}
	if again := mustSighting(t, store, linked.ID); again.Status != "accepted" || again.PossessionID == nil || *again.PossessionID != hoodieID || again.DecidedBy != linked.DecidedBy || again.DecidedAt != linked.DecidedAt {
		t.Fatalf("the sighting should be as before the check: %+v, was %+v", again, linked)
	}
	if outfit, _ := store.GetOutfit(*undone.OutfitID, false); !slices.Contains(outfit.PossessionIDs, hoodieID) || len(outfit.PossessionIDs) != 2 {
		t.Fatalf("the hoodie should be back in the outfit: %v", outfit.PossessionIDs)
	}
	if photoReview, _ := store.GetPhotoReview(undone.ID); photoReview.Status != "done" {
		t.Fatalf("a review whose question is withdrawn waits for nobody: %s", photoReview.Status)
	}
	for _, action := range run.Actions {
		question, _ := store.GetQuestion(action.QuestionID)
		if withdrawn := strings.Contains(string(question.Resolution), `"action":"withdrawn"`); question.AnsweredAt == 0 || withdrawn == (question.SightingID == ruledOn.Sightings[0].ID) {
			t.Errorf("%s after the migration: answered %d, %s", question.ID, question.AnsweredAt, question.Resolution)
		}
	}
	scripted.Respond = linkAnswers("", nil)
	if judgedAgain, err := reviewer.CheckWearableLinks(ctx, possessionstest.TestOwner, []string{hoodieID}); err != nil || judgedAgain.Counts["confirmed"] != 2 {
		t.Fatalf("both withdrawn links should be judged again: %+v, %v", judgedAgain, err)
	}
}
