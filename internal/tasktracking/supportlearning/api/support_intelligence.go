package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/issuecontent"
	issuesmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/supportintelligence"
)

// Advisory support intelligence: incident candidates and next work. Both are
// computed at each read from the board's records and decide nothing; the only
// writes are people's feedback. The rules are in supportintelligence and the
// README's *Support intelligence*.

// staleFeedbackRefusal is feedback refused because what it names changed;
// Current is what stands now, absent when nothing does.
type staleFeedbackRefusal[T any] struct {
	Code    string `json:"code"`
	Error   string `json:"error"`
	Current *T     `json:"current,omitempty"`
}

func (a *API) supportIntelligenceVocabulary(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, model.TheSupportIntelligenceVocabulary())
}

// ============================ Incident candidates ============================

func incidentQueryFromValues(values url.Values) (model.IncidentCandidatesQuery, error) {
	query := model.IncidentCandidatesQuery{AxisID: values.Get("axis_id"), Evidence: model.IncidentEvidence(values.Get("evidence"))}
	var err error
	for name, target := range map[string]*time.Time{"from": &query.From, "to": &query.To} {
		if *target, err = time.Parse(time.RFC3339Nano, values.Get(name)); err != nil {
			return query, fmt.Errorf("%s must be an RFC 3339 time", name)
		}
	}
	for name, target := range map[string]*int{"gap_minutes": &query.GapMinutes, "minimum_cards": &query.MinimumCards} {
		if *target, err = strconv.Atoi(values.Get(name)); err != nil {
			return query, fmt.Errorf("%s must be a whole number", name)
		}
	}
	query.From, query.To = query.From.UTC(), query.To.UTC()
	return query, query.Validate()
}

// incidentGroupsOf applies the grouping rule to the cards placed on the board
// in the query's window, with people's feedback on each group.
func (a *API) incidentGroupsOf(boardID string, query model.IncidentCandidatesQuery) (*model.IncidentCandidates, error) {
	classification, err := a.issues.BoardClassification(boardID)
	if err != nil {
		return nil, err
	}
	if classification.Taxonomy == nil {
		return nil, &refusal{status: http.StatusConflict, message: "the board has no taxonomy, so no axis to group by"}
	}
	if _, found := classification.Taxonomy.AxisByID(query.AxisID); !found {
		return nil, &refusal{status: http.StatusBadRequest, message: fmt.Sprintf("axis %s is not in the board's taxonomy", query.AxisID)}
	}
	cards, err := a.incidentCardsOf(boardID, query)
	if err != nil {
		return nil, err
	}
	groups, err := supportintelligence.GroupIncidents(boardID, query, cards)
	if err != nil {
		return nil, err
	}
	keys := make([]string, len(groups))
	for i, group := range groups {
		keys[i] = group.GroupKey
	}
	feedback, err := a.store.IncidentGroupFeedbackOn(boardID, keys)
	if err != nil {
		return nil, err
	}
	for i := range groups {
		if given := feedback[groups[i].GroupKey]; given != nil {
			groups[i].Feedback = given
		}
	}
	return &model.IncidentCandidates{BoardID: boardID, Rule: model.IncidentGroupingRule, Query: query, CardsConsidered: len(cards), Groups: groups}, nil
}

func (a *API) incidentCardsOf(boardID string, query model.IncidentCandidatesQuery) ([]supportintelligence.IncidentCard, error) {
	placements, err := a.issues.PlacementsOnBoard(boardID)
	if err != nil {
		return nil, err
	}
	inWindow := []*issuesmodel.Placement{}
	for _, placement := range placements {
		if !placement.CreatedAt.Before(query.From) && placement.CreatedAt.Before(query.To) {
			inWindow = append(inWindow, placement)
		}
	}
	if len(inWindow) > model.MaximumIncidentCandidateCards {
		return nil, &refusal{status: http.StatusBadRequest, message: fmt.Sprintf("%d cards were placed in the window; incident candidates read at most %d, so narrow it",
			len(inWindow), model.MaximumIncidentCandidateCards)}
	}
	labels, err := a.issues.LabelsOnAxis(boardID, query.AxisID)
	if err != nil {
		return nil, err
	}
	newest, err := a.issues.NewestClassificationDecisions(boardID)
	if err != nil {
		return nil, err
	}
	cards := make([]supportintelligence.IncidentCard, len(inWindow))
	for i, placement := range inWindow {
		var label *issuesmodel.ClassificationLabel
		if found, ok := labels[placement.CardID]; ok {
			label = &found
		}
		cards[i] = supportintelligence.IncidentEvidenceOf(supportintelligence.IncidentCard{CardID: placement.CardID, PlacedAt: placement.CreatedAt},
			query.AxisID, label, newest[placement.CardID], query.Evidence)
	}
	return cards, nil
}

func (a *API) incidentCandidates(w http.ResponseWriter, r *http.Request) {
	query, err := incidentQueryFromValues(r.URL.Query())
	if err != nil {
		writeCoded(w, http.StatusBadRequest, "query_invalid", err.Error())
		return
	}
	candidates, err := a.incidentGroupsOf(r.PathValue("board"), query)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, candidates)
}

// incidentGroupFeedback keeps a person's verdict on a group, only while the
// group is still exactly what they saw.
func (a *API) incidentGroupFeedback(w http.ResponseWriter, r *http.Request) {
	person := a.personActing(w, r, "feedback on an incident group is a person's, under their own sign-in")
	if person == "" {
		return
	}
	var request model.IncidentGroupFeedbackRequest
	if !decodedValidJSON(w, r, &request) {
		return
	}
	boardID := r.PathValue("board")
	candidates, err := a.incidentGroupsOf(boardID, request.Query)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	group, found := supportintelligence.GroupWithKey(candidates.Groups, request.GroupKey)
	if !found || group.GroupVersion != request.GroupVersion {
		body := staleFeedbackRefusal[model.IncidentCandidateGroup]{Code: "group_changed", Error: "the group is no longer what you saw; read the candidates again"}
		if found {
			body.Current = &group
		}
		writeJSON(w, http.StatusPreconditionFailed, body)
		return
	}
	feedback, err := a.store.RecordIncidentGroupFeedback(model.IncidentGroupFeedback{BoardID: boardID, Rule: model.IncidentGroupingRule, GroupKey: group.GroupKey,
		GroupVersion: group.GroupVersion, CardIDs: supportintelligence.MemberCardIDs(group), Verdict: request.Verdict, Note: request.Note, GivenBy: person})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, feedback)
}

// ============================ Next work ============================

// openCardsOf is every open card on the board as next work reads it: its
// content open and not held, in a column whose ticket lifecycle is not
// resolved or closed and whose work state is not done or dropped.
func (a *API) openCardsOf(boardID string) ([]supportintelligence.NextWorkCard, error) {
	columns, err := a.issues.Columns(boardID)
	if err != nil {
		return nil, err
	}
	columnsByID := map[string]*issuesmodel.Column{}
	for _, column := range columns {
		columnsByID[column.ID] = column
	}
	placements, err := a.issues.PlacementsOnBoard(boardID)
	if err != nil {
		return nil, err
	}
	cardIDs := []string{}
	for _, placement := range placements {
		if columnIsOpen(columnsByID[placement.ColumnID]) {
			cardIDs = append(cardIDs, placement.CardID)
		}
	}
	if len(cardIDs) == 0 {
		return []supportintelligence.NextWorkCard{}, nil
	}
	items, err := a.issues.CardContent(cardIDs)
	if err != nil {
		return nil, &refusal{status: http.StatusBadGateway, message: "reading the cards' content: " + err.Error()}
	}
	assignments, err := a.issues.AssignmentsOfCards(cardIDs)
	if err != nil {
		return nil, err
	}
	ladder, err := a.issues.PriorityLadder(boardID)
	if err != nil {
		return nil, err
	}
	placementsByCard := map[string]*issuesmodel.Placement{}
	for _, placement := range placements {
		placementsByCard[placement.CardID] = placement
	}
	cards := []supportintelligence.NextWorkCard{}
	for _, item := range items {
		card, open := nextWorkCardOf(item, a.issues.CardIsHeld(item), placementsByCard, columnsByID, assignments, ladder)
		if open {
			cards = append(cards, card)
		}
	}
	return cards, nil
}

func columnIsOpen(column *issuesmodel.Column) bool {
	if column == nil {
		return false
	}
	if column.LifecycleState != nil && (*column.LifecycleState == issuesmodel.TicketLifecycleResolved || *column.LifecycleState == issuesmodel.TicketLifecycleClosed) {
		return false
	}
	return column.WorkState == nil || (*column.WorkState != issuesmodel.WorkStateDone && *column.WorkState != issuesmodel.WorkStateDropped)
}

func nextWorkCardOf(item issuecontent.Item, held bool, placements map[string]*issuesmodel.Placement, columns map[string]*issuesmodel.Column,
	assignments map[string][]issuesmodel.CardAssignment, ladder *issuesmodel.PriorityLadder) (supportintelligence.NextWorkCard, bool) {
	cardID, _ := item["id"].(string)
	status, _ := item["status"].(string)
	placement := placements[cardID]
	if placement == nil || status != "open" || held {
		return supportintelligence.NextWorkCard{}, false
	}
	contentVersion, _ := item["updated_at"].(string)
	card := supportintelligence.NextWorkCard{CardID: cardID, ContentVersion: contentVersion, ColumnID: placement.ColumnID, PlacedAt: placement.CreatedAt,
		Priority: issuesmodel.PriorityOfNoteboardItem(item), LifecycleState: columns[placement.ColumnID].LifecycleState, AssigneeIDs: []string{}}
	if level := ladder.LevelFor(card.Priority); level != nil {
		card.PriorityLabel = level.Label
	}
	for _, assignment := range assignments[cardID] {
		card.AssigneeIDs = append(card.AssigneeIDs, assignment.PrincipalID)
	}
	return card, true
}

func (a *API) nextWork(w http.ResponseWriter, r *http.Request) {
	person := a.personActing(w, r, "next work is offered to a person, under their own sign-in")
	if person == "" {
		return
	}
	boardID := r.PathValue("board")
	cards, err := a.openCardsOf(boardID)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	recommendations, err := supportintelligence.NextWorkFor(person, cards)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	feedback, err := a.store.NextWorkFeedbackBy(boardID, person)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range recommendations {
		if given := feedback[recommendations[i].CardID]; given != nil {
			recommendations[i].Feedback = given
		}
	}
	writeJSON(w, http.StatusOK, model.NextWork{BoardID: boardID, Rule: model.NextWorkRule, Ordering: model.NextWorkOrdering, PrincipalID: person,
		Recommendations: recommendations})
}

// nextWorkFeedback keeps a person's verdict on a recommendation, only while
// the card would still be offered to them as they saw it.
func (a *API) nextWorkFeedback(w http.ResponseWriter, r *http.Request) {
	person := a.personActing(w, r, "feedback on next work is a person's, under their own sign-in")
	if person == "" {
		return
	}
	var request model.NextWorkFeedbackRequest
	if !decodedValidJSON(w, r, &request) {
		return
	}
	boardID := r.PathValue("board")
	cards, err := a.openCardsOf(boardID)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	current, offered, err := currentRecommendation(person, request.CardID, cards)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !offered || current.RecommendationVersion != request.RecommendationVersion {
		body := staleFeedbackRefusal[model.NextWorkRecommendation]{Code: "recommendation_changed", Error: "the card is no longer offered as you saw it; read next work again"}
		if offered {
			body.Current = &current
		}
		writeJSON(w, http.StatusPreconditionFailed, body)
		return
	}
	feedback, err := a.store.RecordNextWorkFeedback(model.NextWorkFeedback{BoardID: boardID, CardID: request.CardID, Rule: model.NextWorkRule,
		RecommendationVersion: request.RecommendationVersion, Verdict: request.Verdict, Note: request.Note, GivenBy: person})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, feedback)
}

// currentRecommendation is the card as next work would offer it to person
// now; offered is false when it would not be offered at all.
func currentRecommendation(person, cardID string, cards []supportintelligence.NextWorkCard) (model.NextWorkRecommendation, bool, error) {
	for _, card := range cards {
		if card.CardID != cardID {
			continue
		}
		recommendations, err := supportintelligence.NextWorkFor(person, []supportintelligence.NextWorkCard{card})
		if err != nil || len(recommendations) == 0 {
			return model.NextWorkRecommendation{}, false, err
		}
		return recommendations[0], true, nil
	}
	return model.NextWorkRecommendation{}, false, nil
}
