package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// location-store as it answers GET /journeys: a page of at most limit from
// offset, and a 400 for a limit over its maximum.
func fakeLocationStore(t *testing.T, stored int, requested *[]string) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*requested = append(*requested, r.URL.RequestURI())
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		if limit > journeyPage {
			http.Error(w, fmt.Sprintf("invalid: limit must be between 1 and %d, got %d", journeyPage, limit), http.StatusBadRequest)
			return
		}
		page := []journey{}
		for i := offset; i < min(stored, offset+limit); i++ {
			page = append(page, journey{ID: fmt.Sprintf("trip_%06d", i+1), Kind: "journey"})
		}
		json.NewEncoder(w).Encode(page)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestReadEveryJourneyReadsPastOnePage(t *testing.T) {
	var requested []string
	server := fakeLocationStore(t, journeyPage+7, &requested)
	journeys, err := readEveryJourney(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if len(journeys) != journeyPage+7 || journeys[journeyPage].ID != fmt.Sprintf("trip_%06d", journeyPage+1) {
		t.Fatalf("read %d journeys, want %d in order", len(journeys), journeyPage+7)
	}
	if len(requested) != 2 {
		t.Fatalf("asked %v, want two pages", requested)
	}
}

func TestReadEveryJourneyStopsOnTheEmptyPageAfterAFullOne(t *testing.T) {
	var requested []string
	server := fakeLocationStore(t, journeyPage, &requested)
	journeys, err := readEveryJourney(server.Client(), server.URL)
	if err != nil || len(journeys) != journeyPage || len(requested) != 2 {
		t.Fatalf("read %d journeys in %v (%v), want %d in two asks", len(journeys), requested, err, journeyPage)
	}
}
