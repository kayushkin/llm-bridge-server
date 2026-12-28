package outfits

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/possessions"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/possessions/possessionstest"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/possessions/review"
)

// jacketsAsked records count jackets, a photo each, and has the duplicate
// check ask whether the second is the first. It answers the jackets, their
// reviews and the question.
func jacketsAsked(t *testing.T, count int) (*Store, *Reviewer, []string, []review.PhotoReview, string) {
	t.Helper()
	store := storeOver(possessionstest.OpenAuditStore(t))
	scripted := &possessionstest.ScriptedModels{Answers: map[string]any{}, Respond: matchByLabel(nil)}
	reviewer := auditReviewer(t, store, scripted, nil)
	ids, reviews := []string{}, []review.PhotoReview{}
	for number := 1; number <= count; number++ {
		photoReview := readOutfit(t, reviewer, scripted, fmt.Sprintf("photo_%06d", number), jacket("black jacket"))
		reviews, ids = append(reviews, photoReview), append(ids, pieceOf(t, store, photoReview, "black jacket"))
	}
	scripted.Respond = possessionstest.ClusterAnswers(map[string][][]string{"first": {{ids[0], ids[1]}}, "second": {}}, nil)
	run, err := reviewer.CheckWearableDuplicates(context.Background(), "principal_000001")
	if err != nil {
		t.Fatal(err)
	}
	if run.Counts["asked"] != 1 || len(run.Failures) != 0 {
		t.Fatalf("run = %+v", run)
	}
	return store, reviewer, ids, reviews, run.Actions[0].QuestionID
}

func merge(t *testing.T, store *Store, duplicateID, keptID string) {
	t.Helper()
	if _, err := store.MergePossession(context.Background(), duplicateID, keptID, "principal_000001", "one jacket"); err != nil {
		t.Fatal(err)
	}
}

func wantWithdrawn(t *testing.T, store *Store, questionID, why string) {
	t.Helper()
	question, err := store.GetQuestion(questionID)
	if err != nil {
		t.Fatal(err)
	}
	if question.AnsweredAt == 0 || !strings.Contains(question.AnswerText, why) || !strings.Contains(string(question.Resolution), `"action":"withdrawn"`) {
		t.Fatalf("the question should be withdrawn, saying %q: %+v", why, question)
	}
}

func TestAMergeWithdrawsTheQuestionItSettles(t *testing.T) {
	store, _, jackets, reviews, questionID := jacketsAsked(t, 3)
	merge(t, store, jackets[1], jackets[2])
	if question, _ := store.GetQuestion(questionID); question.AnsweredAt != 0 {
		t.Fatalf("the third jacket took the second's place, so the first is still to be told from it: %+v", question)
	}
	merge(t, store, jackets[0], jackets[2])
	wantWithdrawn(t, store, questionID, "are one record now, "+jackets[2])
	for _, photoReview := range reviews {
		if read, _ := store.GetPhotoReview(photoReview.ID); read.Status != "done" {
			t.Fatalf("%s waits for a question nobody needs to answer: %s", read.ID, read.Status)
		}
	}
}

func TestDeletingARecordWithdrawsTheQuestionAboutIt(t *testing.T) {
	store, _, jackets, _, questionID := jacketsAsked(t, 2)
	if err := store.DeletePossession(jackets[1], "principal_000001"); err != nil {
		t.Fatal(err)
	}
	wantWithdrawn(t, store, questionID, jackets[1]+" is no longer recorded")
}

func TestAnAnswerFollowsMergesMadeSinceTheQuestion(t *testing.T) {
	store, reviewer, jackets, _, questionID := jacketsAsked(t, 3)
	merge(t, store, jackets[1], jackets[2])
	choose(t, reviewer, questionID, 0)
	if question, _ := store.GetQuestion(questionID); question.AnswerChoice == nil || *question.AnswerChoice != 0 || question.AnsweredBy != "principal_000001" {
		t.Fatalf("the merge an answer makes must not withdraw its own question: %+v", question)
	}
	left, err := store.ListPossessions(possessions.PossessionFilter{Kind: "garment"})
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || len(possessionPhotoIDs(t, store, jackets[2])) != 3 {
		t.Fatalf("one jacket with the three photos should be left, the one with more photos: %+v", left)
	}
}

func outfitsAsked(t *testing.T) (*Store, *Reviewer, [2]string, string) {
	t.Helper()
	store, reviewer, scripted, reviews, pieces := twoOutfitsOneDay(t)
	scripted.Respond = outfitAnswers(map[string]outfitComparison{
		"first":  {SameOutfit: true, Reason: "same clothes", Pieces: []pieceAnswer{{Piece: pieces[0], Match: pieces[2]}, {Piece: pieces[1], Match: pieces[3]}}},
		"second": {SameOutfit: true, Reason: "same clothes", Pieces: []pieceAnswer{{Piece: pieces[0], Match: pieces[2]}, {Piece: pieces[1], Match: "not_visible"}}},
	})
	run, err := reviewer.ConsolidateOutfits(context.Background(), "principal_000001")
	if err != nil {
		t.Fatal(err)
	}
	if run.Counts["asked"] != 1 || len(run.Failures) != 0 {
		t.Fatalf("run = %+v", run)
	}
	return store, reviewer, [2]string{*reviews[0].OutfitID, *reviews[1].OutfitID}, run.Actions[0].QuestionID
}

func TestAnOutfitQuestionIsWithdrawnWithItsOutfits(t *testing.T) {
	t.Run("combined", func(t *testing.T) {
		store, _, outfits, questionID := outfitsAsked(t)
		if _, err := store.CombineOutfits(context.Background(), outfits[1], outfits[0], "principal_000001", "one outfit"); err != nil {
			t.Fatal(err)
		}
		wantWithdrawn(t, store, questionID, "are one record now, "+outfits[0])
	})
	t.Run("deleted", func(t *testing.T) {
		store, _, outfits, questionID := outfitsAsked(t)
		if err := store.DeleteOutfit(outfits[1], "principal_000001"); err != nil {
			t.Fatal(err)
		}
		wantWithdrawn(t, store, questionID, outfits[1]+" is no longer recorded")
	})
	t.Run("answered", func(t *testing.T) {
		store, reviewer, _, questionID := outfitsAsked(t)
		choose(t, reviewer, questionID, 0)
		if left, _ := store.ListOutfits("", "", 0, 0); len(left) != 1 {
			t.Fatalf("the answer should combine the outfits: %+v", left)
		}
	})
}
