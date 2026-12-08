package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db"
)

// accessRule decides whether a principal held to its board grants may make one
// request. It runs only for such a principal: the internal service and an
// administrator are past every rule. nil lets the handler run, and a list
// handler then narrows its answer by the access in the context; a *Refusal is
// answered with its status, and any other error is 500.
type accessRule func(r *http.Request, access *PrincipalBoardAccess) error

// routes is every route, each with the rule that holds a principal to it.
// Handler puts the principal gate in front; the bulk card route runs its
// single-card requests through these same routes, so each card meets its
// route's rule as the bulk request's caller.
func (a *API) routes() http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, rule accessRule, handler http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if access := principalBoardAccessFrom(r); access != nil {
				if err := rule(r, access); err != nil {
					writeRefusal(w, err)
					return
				}
			}
			handler(w, r)
		})
	}
	view, edit, administer := BoardAccessView, BoardAccessEdit, BoardAccessAdminister
	duty := func(h http.HandlerFunc) http.HandlerFunc { return a.requiringSupportRouting(a.requiringBoard(h)) }
	// A board's routing and SLA read with their switch off, since that is how
	// a client learns the switch is off; everything under them needs it on.
	routing := func(h http.HandlerFunc) http.HandlerFunc { return a.requiringBoard(a.requiringSupportRouting(h)) }
	sla := func(h http.HandlerFunc) http.HandlerFunc { return a.requiringBoard(a.requiringSLA(h)) }

	handle("GET /health", anyone, a.health)

	// Vocabularies name no board and hold no card content.
	handle("GET /entity-types", anyone, a.entityTypes)
	handle("GET /message-trigger-options", anyone, a.messageTriggerOptions)
	handle("GET /suggestion-kinds", anyone, a.suggestionKinds)
	handle("GET /ticket-channels", anyone, a.ticketChannels)
	handle("GET /ticket-lifecycle-states", anyone, a.ticketLifecycleStates)
	handle("GET /note-visibilities", anyone, a.noteVisibilities)
	handle("GET /assignment-strategies", anyone, a.assignmentStrategies)
	handle("GET /work-states", anyone, a.workStates)
	handle("GET /routing-vocabulary", anyone, a.routingVocabulary)
	handle("GET /sla-vocabulary", anyone, a.slaVocabulary)
	handle("GET /classification-learning-vocabulary", anyone, a.classificationLearningVocabulary)
	handle("GET /support-intelligence-vocabulary", anyone, a.supportIntelligenceVocabulary)

	// Lists the handler narrows to what the caller may view.
	handle("GET /boards", anyone, a.listBoards)
	handle("GET /assignments", anyone, a.assignmentsByPrincipal)
	handle("GET /search", anyone, a.search)
	handle("GET /tickets", anyone, a.listTickets)
	handle("GET /entities/{type}/{ref}/cards", anyone, a.entityCards)
	// A principal who creates a board administers it.
	handle("POST /boards", anyone, a.createBoard)
	// Names no card of its own: each card in the request goes through its
	// single-card route, as this caller.
	handle("GET /bulk-card-commands", anyone, a.bulkCardCommandOptions)
	handle("POST /bulk-card-commands", anyone, a.runBulkCardCommand)

	// Entity tags are one tag space shared by every board and every kind of
	// entity; nothing yet says which principal may read or write them.
	entityTagsRefused := refused("entity tags are not available under principal enforcement")
	handle("GET /tags", refused("the tag listing spans every board and is not available under principal enforcement"), a.allTags)
	handle("GET /entities/{type}/{ref}/tags", entityTagsRefused, a.listEntityTags)
	handle("POST /entities/{type}/{ref}/tags", entityTagsRefused, a.addEntityTag)
	handle("DELETE /entities/{type}/{ref}/tags/{tag}", entityTagsRefused, a.removeEntityTag)

	handle("GET /boards/{board}", onBoard(view), a.getBoard)
	handle("PATCH /boards/{board}", onBoard(administer), a.patchBoard)
	handle("DELETE /boards/{board}", onBoard(administer), a.deleteBoard)
	handle("GET /boards/{board}/access", onBoard(view), a.boardCallerAccess)
	handle("GET /boards/{board}/card-page", onBoard(view), a.boardCardPage)
	handle("GET /boards/{board}/columns", onBoard(view), a.listColumns)
	handle("POST /boards/{board}/columns", onBoard(administer), a.createColumn)
	handle("POST /boards/{board}/columns/reorder", onBoard(administer), a.reorderColumns)
	handle("GET /boards/{board}/cards", onBoard(view), a.listBoardCards)
	handle("POST /boards/{board}/cards", onBoard(edit), a.createCardOnBoard)
	handle("PUT /boards/{board}/cards/{card}", a.attachingACard, a.attachCardToBoard)
	handle("DELETE /boards/{board}/cards/{card}", onBoard(edit), a.detachCardFromBoard)
	handle("GET /boards/{board}/cards/{card}/effective-defaults", onBoard(view), a.cardEffectiveDefaults)
	handle("GET /boards/{board}/cards/{card}/classification", onBoard(view), a.cardClassificationLabels)
	handle("GET /boards/{board}/priority-levels", onBoard(view), a.getPriorityLevels)
	handle("PUT /boards/{board}/priority-levels", onBoard(administer), a.putPriorityLevels)
	handle("GET /boards/{board}/tag-rules", onBoard(view), a.getTagRules)
	handle("PUT /boards/{board}/tag-rules", onBoard(administer), a.putTagRules)
	handle("GET /boards/{board}/effective-defaults", onBoard(view), a.boardEffectiveDefaults)
	// Triggers name who gets texted and what they are sent.
	handle("GET /boards/{board}/message-triggers", onBoard(administer), a.listMessageTriggers)
	handle("POST /boards/{board}/message-triggers", onBoard(administer), a.createMessageTrigger)
	handle("GET /boards/{board}/message-deliveries", onBoard(administer), a.boardMessageDeliveries)

	// Reading decisions and labels: can_view. A review sets a card's labels:
	// can_edit. The taxonomy and policy: can_administer. Publishing a decision
	// is the classifier's, as the internal service.
	handle("GET /boards/{board}/classification", onBoard(view), a.boardClassificationSettings)
	handle("PUT /boards/{board}/classification/taxonomy", onBoard(administer), a.boardClassificationTaxonomy)
	handle("PUT /boards/{board}/classification/policy", onBoard(administer), a.boardClassificationPolicy)
	handle("GET /boards/{board}/classification/decisions", onBoard(view), a.listClassificationDecisions)
	handle("POST /boards/{board}/classification/decisions", publishedByTheClassifier, a.publishClassificationDecision)
	handle("GET /boards/{board}/classification/decisions/{decision}", onBoard(view), a.classificationDecisionDetail)
	handle("POST /boards/{board}/classification/decisions/{decision}/reviews", onBoard(edit), a.reviewClassificationDecision)

	// Who is on duty, the policy and its decisions name colleagues and why
	// each was passed over, so reading them is for those who work the board:
	// can_edit. Going on duty is theirs too. The settings, the policy and the
	// holds: can_administer.
	handle("GET /boards/{board}/duty", onBoard(edit), duty(a.boardDuty))
	handle("PUT /boards/{board}/duty/settings", onBoard(administer), duty(a.setBoardDutySettings))
	handle("POST /boards/{board}/duty/claims", onBoard(edit), duty(a.claimBoardDuty))
	handle("GET /boards/{board}/routing", onBoard(edit), a.requiringBoard(a.boardRouting))
	handle("GET /boards/{board}/routing/revisions", onBoard(edit), routing(a.listRoutingRevisions))
	handle("POST /boards/{board}/routing/revisions", onBoard(administer), routing(a.createRoutingRevision))
	handle("GET /boards/{board}/routing/revisions/{number}", onBoard(edit), routing(a.boardRoutingRevisionByNumber))
	handle("POST /boards/{board}/routing/activate", onBoard(administer), routing(func(w http.ResponseWriter, r *http.Request) { a.switchBoardRouting(w, r, true) }))
	handle("POST /boards/{board}/routing/deactivate", onBoard(administer), routing(func(w http.ResponseWriter, r *http.Request) { a.switchBoardRouting(w, r, false) }))
	handle("POST /boards/{board}/routing/simulate", onBoard(administer), routing(a.simulateBoardRouting))
	handle("GET /boards/{board}/routing/decisions", onBoard(edit), routing(a.boardRoutingDecisions))
	handle("GET /boards/{board}/routing/holds", onBoard(edit), routing(a.boardRoutingHolds))
	handle("POST /boards/{board}/routing/holds/reevaluate", onBoard(administer), routing(a.reevaluateBoardRoutingHolds))
	handle("POST /boards/{board}/routing/holds/{hold}/cancel", onBoard(administer), routing(a.cancelBoardRoutingHold))

	// The policy, a report and how tickets stand: can_view, as the tickets
	// themselves are. Asking for an export is asking for what the report
	// holds, so it is can_view too. Writing a revision, publishing,
	// withdrawing and previewing: can_administer.
	// Classification learning: reading a board's datasets, evaluations and
	// reports needs view on it; freezing data, adding candidates and running
	// evaluations need administer, and so do promotion and replay, which a
	// person makes under their own sign-in. Each part has its switch.
	learning := func(h http.HandlerFunc) http.HandlerFunc {
		return a.requiringBoard(a.requiringClassificationLearning(h))
	}
	promotion := func(h http.HandlerFunc) http.HandlerFunc {
		return a.requiringBoard(a.requiringClassificationPromotion(h))
	}
	handle("GET /boards/{board}/classification/datasets", onBoard(view), learning(a.listClassificationDatasets))
	handle("POST /boards/{board}/classification/datasets", onBoard(administer), learning(a.createClassificationDataset))
	handle("GET /boards/{board}/classification/candidates", onBoard(view), learning(a.listClassificationCandidates))
	handle("POST /boards/{board}/classification/candidates", onBoard(administer), learning(a.createClassificationCandidate))
	handle("GET /boards/{board}/classification/evaluations", onBoard(view), learning(a.listClassificationEvaluations))
	handle("POST /boards/{board}/classification/evaluations", onBoard(administer), learning(a.requiringModelOperations(a.createClassificationEvaluation)))
	handle("GET /boards/{board}/classification/promotion", onBoard(view), learning(a.boardClassificationPromotion))
	handle("GET /boards/{board}/classification/promotion/history", onBoard(view), learning(a.classificationPromotionHistory))
	handle("POST /boards/{board}/classification/promotion/promote", onBoard(administer), promotion(a.promoteClassificationCandidate))
	handle("POST /boards/{board}/classification/promotion/withdraw", onBoard(administer), promotion(a.withdrawClassificationPromotion))
	handle("GET /boards/{board}/classification/replays", onBoard(view), learning(a.listClassificationReplays))
	handle("POST /boards/{board}/classification/replays", onBoard(administer), promotion(a.requiringModelOperations(a.createClassificationReplay)))
	handle("GET /boards/{board}/classification/stale-cards", onBoard(view), learning(a.classificationStaleCards))
	handle("GET /boards/{board}/classification/reports/disagreement", onBoard(view), learning(a.classificationDisagreementReport))
	handle("GET /boards/{board}/classification/reports/drift", onBoard(view), learning(a.classificationDriftReport))

	// Support intelligence is advice: reading incident candidates needs view;
	// next work is offered to a person who may edit the board, and feedback
	// on either is a person's own.
	intelligence := func(h http.HandlerFunc) http.HandlerFunc { return a.requiringBoard(a.requiringSupportIntelligence(h)) }
	handle("GET /boards/{board}/intelligence/incident-candidates", onBoard(view), intelligence(a.incidentCandidates))
	handle("POST /boards/{board}/intelligence/incident-candidates/feedback", onBoard(edit), intelligence(a.incidentGroupFeedback))
	handle("GET /boards/{board}/intelligence/next-work", onBoard(edit), intelligence(a.nextWork))
	handle("POST /boards/{board}/intelligence/next-work/feedback", onBoard(edit), intelligence(a.nextWorkFeedback))

	handle("GET /boards/{board}/sla", onBoard(view), a.requiringBoard(a.boardSLA))
	handle("GET /boards/{board}/sla/revisions", onBoard(view), sla(a.listSLARevisions))
	handle("POST /boards/{board}/sla/revisions", onBoard(administer), sla(a.createSLARevision))
	handle("GET /boards/{board}/sla/revisions/{number}", onBoard(view), sla(a.boardSLARevisionByNumber))
	handle("POST /boards/{board}/sla/publish", onBoard(administer), sla(a.publishBoardSLA))
	handle("POST /boards/{board}/sla/withdraw", onBoard(administer), sla(a.withdrawBoardSLA))
	handle("GET /boards/{board}/sla/publications", onBoard(view), sla(a.boardSLAPublications))
	handle("POST /boards/{board}/sla/preview", onBoard(administer), sla(a.previewBoardSLA))
	handle("GET /boards/{board}/sla/report", onBoard(view), sla(a.boardSLAReport))
	handle("GET /boards/{board}/sla/exports", onBoard(view), sla(a.listSLAExports))
	handle("POST /boards/{board}/sla/exports", onBoard(view), sla(a.createSLAExport))

	columnOf := a.boardOfRecord("column", "", func(id string) (string, error) {
		column, err := a.store.GetColumn(id)
		if err != nil {
			return "", err
		}
		return column.BoardID, nil
	})
	handle("GET /columns/{column}", columnOf(view), a.getColumn)
	handle("PATCH /columns/{column}", columnOf(administer), a.patchColumn)
	handle("DELETE /columns/{column}", columnOf(administer), a.deleteColumn)
	handle("GET /columns/{column}/cards", columnOf(view), a.columnCards)

	handle("GET /cards/{card}", a.onCard(view), a.cardDetail)
	handle("PATCH /cards/{card}", a.onCard(edit), a.patchCard)
	handle("DELETE /cards/{card}", a.onCard(edit), a.deleteCard)
	handle("POST /cards/{card}/move", a.onCard(edit), a.moveCard)
	handle("POST /cards/{card}/hold", a.onCard(edit), func(w http.ResponseWriter, r *http.Request) { a.holdCard(w, r, true) })
	handle("POST /cards/{card}/unhold", a.onCard(edit), func(w http.ResponseWriter, r *http.Request) { a.holdCard(w, r, false) })
	handle("GET /cards/{card}/placements", a.onCard(view), a.cardPlacements)
	handle("GET /cards/{card}/timeline", a.onCard(view), a.cardTimeline)
	handle("GET /cards/{card}/sla", a.onCard(view), a.requiringSLA(a.cardSLA))
	handle("GET /cards/{card}/links", a.onCard(view), a.listCardLinks)
	handle("POST /cards/{card}/links", a.onCard(edit), a.createCardLink)
	handle("GET /cards/{card}/events", a.onCard(view), a.listCardEvents)
	handle("POST /cards/{card}/events", a.onCard(edit), a.createCardEvent)
	handle("GET /cards/{card}/notes", a.onCard(view), a.listCardNotes)
	handle("POST /cards/{card}/notes", a.onCard(edit), a.createCardNote)
	handle("GET /cards/{card}/suggestions", a.onCard(view), a.listCardSuggestions)
	handle("POST /cards/{card}/suggestions", a.onCard(edit), a.createSuggestion)
	handle("GET /cards/{card}/time-entries", a.onCard(view), a.listCardTimeEntries)
	handle("POST /cards/{card}/time-entries", a.onCard(edit), a.createTimeEntry)
	handle("GET /cards/{card}/ticket", a.onCard(view), a.getCardTicket)
	handle("PUT /cards/{card}/ticket", a.onCard(edit), a.putCardTicket)
	handle("DELETE /cards/{card}/ticket", a.onCard(edit), a.deleteCardTicket)
	handle("GET /cards/{card}/attachments", a.onCard(view), a.listCardAttachments)
	handle("POST /cards/{card}/attachments", a.onCard(edit), a.attachFileToCard)
	handle("DELETE /cards/{card}/attachments/{file}", a.onCard(edit), a.detachAttachment)
	handle("GET /cards/{card}/attachments/{file}/content", a.onCard(view), a.cardAttachmentContent)
	handle("GET /cards/{card}/assignments", a.onCard(view), a.cardAssignments)
	handle("PUT /cards/{card}/assignments/{principal}", a.onCard(edit), a.assignPrincipal)
	handle("DELETE /cards/{card}/assignments/{principal}", a.onCard(edit), a.unassignPrincipal)
	handle("GET /cards/{card}/routing", a.onCard(view), a.requiringSupportRouting(a.cardRouting))
	handle("POST /cards/{card}/routing/evaluate", a.onCard(edit), a.requiringSupportRouting(a.evaluateCardRouting))

	handle("DELETE /links/{link}", a.cardOfRecord("link", "deleting a link", a.store.CardIDOfLink, edit), a.deleteLink)
	handle("DELETE /notes/{note}", a.cardOfRecord("note", "deleting a note", a.store.CardIDOfNote, edit), a.deleteNote)
	// A suggestion is read by whoever may view its card and decided by whoever
	// may edit it, on every board the card sits on.
	handle("GET /suggestions/{suggestion}", a.cardOfRecord("suggestion", "", a.store.CardIDOfSuggestion, view), a.suggestionByID)
	handle("POST /suggestions/{suggestion}/accept", a.cardOfRecord("suggestion", "", a.store.CardIDOfSuggestion, edit), a.acceptSuggestion)
	handle("POST /suggestions/{suggestion}/dismiss", a.cardOfRecord("suggestion", "", a.store.CardIDOfSuggestion, edit), a.dismissSuggestion)

	// The handler holds a heartbeat to the person on duty, and a release to
	// them or an administrator of the board.
	dutyClaimOf := a.boardOfRecord("claim", "a duty claim", func(id string) (string, error) {
		claim, err := a.store.GetDutyClaim(id)
		if err != nil {
			return "", err
		}
		return claim.BoardID, nil
	})
	handle("POST /duty-claims/{claim}/heartbeat", dutyClaimOf(view), a.requiringSupportRouting(a.withDutyClaim(a.heartbeatDutyClaim)))
	handle("POST /duty-claims/{claim}/release", dutyClaimOf(view), a.requiringSupportRouting(a.withDutyClaim(a.releaseDutyClaim)))
	routingDecisionOf := a.boardOfRecord("decision", "a routing decision", func(id string) (string, error) {
		decision, err := a.store.GetRoutingDecision(id)
		if err != nil {
			return "", err
		}
		return decision.BoardID, nil
	})
	handle("GET /routing-decisions/{decision}", routingDecisionOf(edit), a.requiringSupportRouting(a.routingDecisionByID))
	// Whoever may view the board now: an export made while its requester could
	// see the board is not handed over after they no longer can. The handler
	// then holds a person to their own exports.
	slaExportOf := a.boardOfRecord("export", "an SLA export", func(id string) (string, error) {
		export, err := a.store.GetSLAExport(id)
		if err != nil {
			return "", err
		}
		return export.BoardID, nil
	})
	handle("GET /sla-exports/{export}", slaExportOf(view), a.requiringSLA(a.slaExport))
	// A learning record is read by whoever may view its board now, and
	// frozen again by whoever administers it.
	datasetOf := a.boardOfRecord("dataset", "a classification dataset", func(id string) (string, error) {
		dataset, err := a.store.GetClassificationDataset(id)
		if err != nil {
			return "", err
		}
		return dataset.BoardID, nil
	})
	handle("GET /classification-datasets/{dataset}", datasetOf(view), a.requiringClassificationLearning(a.classificationDataset))
	handle("GET /classification-datasets/{dataset}/revisions", datasetOf(view), a.requiringClassificationLearning(a.listClassificationDatasetRevisions))
	handle("POST /classification-datasets/{dataset}/revisions", datasetOf(administer), a.requiringClassificationLearning(a.freezeClassificationDatasetRevision))
	datasetRevisionOf := a.boardOfRecord("revision", "a classification dataset revision", func(id string) (string, error) {
		revision, err := a.store.GetClassificationDatasetRevision(id)
		if err != nil {
			return "", err
		}
		return revision.BoardID, nil
	})
	handle("GET /classification-dataset-revisions/{revision}", datasetRevisionOf(view), a.requiringClassificationLearning(a.classificationDatasetRevision))
	handle("GET /classification-dataset-revisions/{revision}/items", datasetRevisionOf(view), a.requiringClassificationLearning(a.listClassificationDatasetItems))
	candidateOf := a.boardOfRecord("candidate", "a classification candidate", func(id string) (string, error) {
		candidate, err := a.store.GetClassificationCandidate(id)
		if err != nil {
			return "", err
		}
		return candidate.BoardID, nil
	})
	handle("GET /classification-candidates/{candidate}", candidateOf(view), a.requiringClassificationLearning(a.classificationCandidate))
	evaluationOf := a.boardOfRecord("evaluation", "a classification evaluation", func(id string) (string, error) {
		evaluation, err := a.store.GetClassificationEvaluation(id)
		if err != nil {
			return "", err
		}
		return evaluation.BoardID, nil
	})
	handle("GET /classification-evaluations/{evaluation}", evaluationOf(view), a.requiringClassificationLearning(a.classificationEvaluation))
	handle("GET /classification-evaluations/{evaluation}/results", evaluationOf(view), a.requiringClassificationLearning(a.listClassificationEvaluationResults))
	replayOf := a.boardOfRecord("replay", "a classification replay", func(id string) (string, error) {
		replay, err := a.store.GetClassificationReplay(id)
		if err != nil {
			return "", err
		}
		return replay.BoardID, nil
	})
	handle("GET /classification-replays/{replay}", replayOf(view), a.requiringClassificationLearning(a.classificationReplay))
	handle("GET /sla-exports/{export}/content", slaExportOf(view), a.requiringSLA(a.slaExportContent))
	messageTriggerOf := a.boardOfRecord("trigger", "a message trigger", func(id string) (string, error) {
		trigger, err := a.store.GetMessageTrigger(id)
		if err != nil {
			return "", err
		}
		return trigger.BoardID, nil
	})
	handle("GET /message-triggers/{trigger}", messageTriggerOf(administer), a.getMessageTrigger)
	handle("PATCH /message-triggers/{trigger}", messageTriggerOf(administer), a.patchMessageTrigger)
	handle("DELETE /message-triggers/{trigger}", messageTriggerOf(administer), a.deleteMessageTrigger)

	return answeringRoutingFailuresInJSON(mux)
}

// answeringRoutingFailuresInJSON answers a path no route has, and a method a
// path does not take, as every handler answers a failure: {"error": …}, with
// the Allow header the mux sets on a 405.
func answeringRoutingFailuresInJSON(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler, pattern := mux.Handler(r)
		if pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		answer := newCapturedResponse()
		handler.ServeHTTP(answer, r)
		if allow := answer.header.Get("Allow"); allow != "" {
			w.Header().Set("Allow", allow)
		}
		writeError(w, answer.status, strings.ToLower(http.StatusText(answer.status)))
	})
}

func anyone(*http.Request, *PrincipalBoardAccess) error { return nil }

func refused(message string) accessRule {
	return func(*http.Request, *PrincipalBoardAccess) error {
		return &Refusal{Status: http.StatusForbidden, Message: message}
	}
}

// onBoard holds the caller to a level on the board in the path.
func onBoard(needed BoardAccessLevel) accessRule {
	return func(r *http.Request, access *PrincipalBoardAccess) error {
		return requireOnBoard(access, r.PathValue("board"), needed, r.Method+" "+r.URL.Path)
	}
}

// onCard holds the caller to a level on the card in the path, by the boards it
// sits on, and to viewing the board a board_id query names.
func (a *API) onCard(needed BoardAccessLevel) accessRule {
	return func(r *http.Request, access *PrincipalBoardAccess) error {
		if boardID := r.URL.Query().Get("board_id"); boardID != "" {
			if err := requireOnBoard(access, boardID, BoardAccessView, "board_id"); err != nil {
				return err
			}
		}
		return a.requireOnCard(access, r.PathValue("card"), needed, r.Method+" "+r.URL.Path)
	}
}

// attachingACard is PUT /boards/{board}/cards/{card}: the item must already be
// a card this principal can see, or any issue could be pulled onto a board and
// read through it.
func (a *API) attachingACard(r *http.Request, access *PrincipalBoardAccess) error {
	if err := requireOnBoard(access, r.PathValue("board"), BoardAccessEdit, "attaching a card to a board"); err != nil {
		return err
	}
	return a.requireOnCard(access, r.PathValue("card"), BoardAccessView, "attaching a card")
}

// publishedByTheClassifier refuses every principal: decisions are published by
// the classifier as the internal service. One who cannot see the board is told
// it does not exist.
func publishedByTheClassifier(r *http.Request, access *PrincipalBoardAccess) error {
	if access.LevelOn(r.PathValue("board")) < BoardAccessView {
		return refuseUnseen
	}
	return &Refusal{Status: http.StatusForbidden, Message: "decisions are published by the classifier, as the internal service"}
}

// boardOfRecord holds the caller to a level on the board that owns the record
// named by a path value. A record that does not exist is unseen. An empty what
// names the request itself in a refusal.
func (a *API) boardOfRecord(pathValue, what string, boardIDOf func(id string) (string, error)) func(BoardAccessLevel) accessRule {
	return func(needed BoardAccessLevel) accessRule {
		return func(r *http.Request, access *PrincipalBoardAccess) error {
			boardID, err := boardIDOf(r.PathValue(pathValue))
			if errors.Is(err, db.ErrNotFound) {
				return refuseUnseen
			}
			if err != nil {
				return err
			}
			return requireOnBoard(access, boardID, needed, whatOf(r, what))
		}
	}
}

// cardOfRecord holds the caller to a level on the card that owns the record
// named by a path value.
func (a *API) cardOfRecord(pathValue, what string, cardIDOf func(id string) (string, error), needed BoardAccessLevel) accessRule {
	return func(r *http.Request, access *PrincipalBoardAccess) error {
		cardID, err := cardIDOf(r.PathValue(pathValue))
		if errors.Is(err, db.ErrNotFound) {
			return refuseUnseen
		}
		if err != nil {
			return err
		}
		return a.requireOnCard(access, cardID, needed, whatOf(r, what))
	}
}

func whatOf(r *http.Request, what string) string {
	if what == "" {
		return r.Method + " " + r.URL.Path
	}
	return what
}

// requiringBoard answers 404 for a board in the path that does not exist.
func (a *API) requiringBoard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := a.store.GetBoard(r.PathValue("board")); err != nil {
			mapDBErr(w, err)
			return
		}
		next(w, r)
	}
}
