// Command budget-match-trips reads location-store's journeys and asks
// budget-store to suggest, for each, the spending dated during it. It
// decides nothing: every link it makes is a suggestion the operator
// confirms or removes. Both stores answer inside llm-bridge-server, reached
// through recordsaccess's three settings (LLM_BRIDGE_URL,
// LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN and LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID,
// whose books and journeys).
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/recordsaccess"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

const commandName = "budget-match-trips"

func settingDefinitions() []servicesettings.Definition {
	return append(recordsaccess.SettingDefinitions(), []servicesettings.Definition{
		{Key: "timezone", EnvironmentVariable: "BUDGET_TRIPS_TIMEZONE", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeString, Required: true,
			Description: "The operator's time zone (an IANA name); a journey's start and end times become the local days the bank dates charges by."},
		{Key: "home_markers", EnvironmentVariable: "BUDGET_TRIPS_HOME_MARKERS", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeString, Required: true,
			Description: "Comma-separated text that marks a charge as made at home (a city and state as the bank prints them); such charges are never suggested for a trip. A marker matches anywhere in the text and cannot hold a comma: write \"CITY\", not \"CITY, ST\"."},
	}...)
}

type journey struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	StartedAt int64  `json:"started_at"`
	EndedAt   int64  `json:"ended_at"`
	Title     string `json:"title"`
}

func main() {
	since := flag.String("since", "", "only journeys that ended on or after this day (YYYY-MM-DD); empty for all")
	flag.Parse()
	settings, err := servicesettings.New(commandName, []string{"BUDGET_TRIPS_"}, settingDefinitions(), servicesettings.ProcessEnvironment())
	if err != nil {
		log.Fatalf("read settings: %v", err)
	}
	if err := settings.CheckRequired(); err != nil {
		log.Fatalf("read settings: %v", err)
	}
	access, err := recordsaccess.Open(settings)
	if err != nil {
		log.Fatalf("read settings: %v", err)
	}
	location, err := time.LoadLocation(settings.String("timezone"))
	if err != nil {
		log.Fatalf("timezone: %v", err)
	}
	markers := []string{}
	for _, m := range strings.Split(settings.String("home_markers"), ",") {
		if m = strings.TrimSpace(m); m != "" {
			markers = append(markers, m)
		}
	}
	if len(markers) == 0 {
		log.Fatalf("BUDGET_TRIPS_HOME_MARKERS names no marker")
	}
	client := &http.Client{Timeout: 60 * time.Second}
	journeys, err := readEveryJourney(client, access.StoreURL(recordsaccess.LocationsPath))
	if err != nil {
		log.Fatalf("read journeys: %v", err)
	}
	budget := access.StoreURL(recordsaccess.BudgetPath)
	total := 0
	for _, j := range journeys {
		if j.Kind != "journey" || j.StartedAt == 0 || j.EndedAt == 0 {
			continue
		}
		first := time.Unix(j.StartedAt, 0).In(location).Format("2006-01-02")
		last := time.Unix(j.EndedAt, 0).In(location).Format("2006-01-02")
		if *since != "" && last < *since {
			continue
		}
		body, err := json.Marshal(map[string]any{"first_day": first, "last_day": last, "home_markers": markers})
		if err != nil {
			log.Fatal(err)
		}
		var answer struct {
			Suggested int `json:"suggested"`
		}
		if err := call(client, http.MethodPost, fmt.Sprintf("%s/trips/%s/suggest", budget, j.ID), body, &answer); err != nil {
			log.Fatalf("suggest for %s: %v", j.ID, err)
		}
		if answer.Suggested > 0 {
			log.Printf("%s (%s to %s, %s): %d suggested", j.ID, first, last, j.Title, answer.Suggested)
		}
		total += answer.Suggested
	}
	log.Printf("%d suggestions across %d journeys", total, len(journeys))
}

// journeyPage is location-store's largest page of GET /journeys; it answers a
// larger limit with a 400.
const journeyPage = 1000

// readEveryJourney reads location-store's journeys a page at a time until a
// short page, so none is left unread however many there are.
func readEveryJourney(client *http.Client, locationStore string) ([]journey, error) {
	var journeys []journey
	for offset := 0; ; offset += journeyPage {
		var page []journey
		if err := call(client, http.MethodGet, fmt.Sprintf("%s/journeys?limit=%d&offset=%d", locationStore, journeyPage, offset), nil, &page); err != nil {
			return nil, err
		}
		journeys = append(journeys, page...)
		if len(page) < journeyPage {
			return journeys, nil
		}
	}
}

func call(client *http.Client, method, url string, body []byte, into any) error {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequest(method, url, reader)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode >= 300 {
		return fmt.Errorf("%s %s answered %s: %s", method, url, response.Status, strings.TrimSpace(string(answer)))
	}
	return json.Unmarshal(answer, into)
}
