package routeaccess

import "fmt"

// The rule and descriptions of the support learning store's routes
// (internal/tasktracking/supportlearning/api, mounted by
// support_learning_routes.go). They are kept here and added to
// RouteAccessRules, routeDescriptions and the README's group order at start,
// so the shared tables gain them in one place.

// supportLearningRouteRule is the rule of every support learning route.
var supportLearningRouteRule = RouteAccessRule{Class: RoutePrincipalOrSessionAgentThroughStoreProxy, Reason: "the support learning store as the caller's principal, in this process: it holds the caller to the board a route names, or the board of the record it names, by the caller's board grants as issues does (404 for a board the caller may not view), and a promotion, a replay, next work and feedback are a person's own, refused to the internal service and to a session's agent"}

const routeGroupSupportLearning routeGroup = "The support learning store, mounted in this process"

var supportLearningRouteDescriptions = map[string]routeDescription{
	"GET /support-learning/classification-learning-vocabulary":                        {routeGroupSupportLearning, "Every value classification learning's records carry, every bound, and whether each switch is on"},
	"GET /support-learning/support-intelligence-vocabulary":                           {routeGroupSupportLearning, "The grouping and next work rules, their evidence kinds, verdicts and bounds"},
	"GET /support-learning/boards/{board}/classification/datasets":                    {routeGroupSupportLearning, "A board's evaluation datasets"},
	"POST /support-learning/boards/{board}/classification/datasets":                   {routeGroupSupportLearning, "Name a dataset: a set of the board's axes; 201"},
	"GET /support-learning/boards/{board}/classification/candidates":                  {routeGroupSupportLearning, "A board's classifier candidates"},
	"POST /support-learning/boards/{board}/classification/candidates":                 {routeGroupSupportLearning, "Add a classifier candidate: a model-store model or role; 201"},
	"GET /support-learning/boards/{board}/classification/evaluations":                 {routeGroupSupportLearning, "A board's evaluations, newest first"},
	"POST /support-learning/boards/{board}/classification/evaluations":                {routeGroupSupportLearning, "Evaluate a candidate against a frozen dataset revision, as a classification.run operation"},
	"GET /support-learning/boards/{board}/classification/promotion":                   {routeGroupSupportLearning, "The candidate promoted for a board, with its ETag"},
	"GET /support-learning/boards/{board}/classification/promotion/history":           {routeGroupSupportLearning, "Every promotion and withdrawal on a board"},
	"POST /support-learning/boards/{board}/classification/promotion/promote":          {routeGroupSupportLearning, "A person promotes an evaluated candidate, against the promotion they read (If-Match)"},
	"POST /support-learning/boards/{board}/classification/promotion/withdraw":         {routeGroupSupportLearning, "A person withdraws the promotion, against the promotion they read (If-Match)"},
	"GET /support-learning/boards/{board}/classification/replays":                     {routeGroupSupportLearning, "A board's replays, newest first"},
	"POST /support-learning/boards/{board}/classification/replays":                    {routeGroupSupportLearning, "A person replays cards with the promoted candidate, one board_classification.run each"},
	"GET /support-learning/boards/{board}/classification/stale-cards":                 {routeGroupSupportLearning, "Cards whose newest decision predates the board's taxonomy, policy or text now"},
	"GET /support-learning/boards/{board}/classification/reports/disagreement":        {routeGroupSupportLearning, "Where people's reviews disagreed with the classifier, from `from` to `to`"},
	"GET /support-learning/boards/{board}/classification/reports/drift":               {routeGroupSupportLearning, "The disagreement report per `period_days`, from `from` to `to`"},
	"GET /support-learning/boards/{board}/intelligence/incident-candidates":           {routeGroupSupportLearning, "Groups of cards that may be one incident, with their evidence and feedback"},
	"POST /support-learning/boards/{board}/intelligence/incident-candidates/feedback": {routeGroupSupportLearning, "A person's verdict on an incident group, while it is still what they saw; 201"},
	"GET /support-learning/boards/{board}/intelligence/next-work":                     {routeGroupSupportLearning, "The open cards a person might take next, in order, with their feedback"},
	"POST /support-learning/boards/{board}/intelligence/next-work/feedback":           {routeGroupSupportLearning, "A person's verdict on a recommendation, while it is still offered as they saw it; 201"},
	"GET /support-learning/classification-datasets/{dataset}":                         {routeGroupSupportLearning, "One dataset"},
	"GET /support-learning/classification-datasets/{dataset}/revisions":               {routeGroupSupportLearning, "A dataset's frozen revisions, newest first"},
	"POST /support-learning/classification-datasets/{dataset}/revisions":              {routeGroupSupportLearning, "Freeze the dataset's reviewed labels under the board's taxonomy revision now; 201, or 200 when nothing changed"},
	"GET /support-learning/classification-dataset-revisions/{revision}":               {routeGroupSupportLearning, "One dataset revision"},
	"GET /support-learning/classification-dataset-revisions/{revision}/items":         {routeGroupSupportLearning, "A revision's items, a page at a time"},
	"GET /support-learning/classification-candidates/{candidate}":                     {routeGroupSupportLearning, "One candidate"},
	"GET /support-learning/classification-evaluations/{evaluation}":                   {routeGroupSupportLearning, "One evaluation, brought up to date with its operation"},
	"GET /support-learning/classification-evaluations/{evaluation}/results":           {routeGroupSupportLearning, "An evaluation's results by `outcome`, a page at a time"},
	"GET /support-learning/classification-replays/{replay}":                           {routeGroupSupportLearning, "One replay, each card brought up to date with its operation"},
}

func init() {
	for pattern, description := range supportLearningRouteDescriptions {
		if _, taken := RouteAccessRules[pattern]; taken {
			panic(fmt.Sprintf("route %s has two access rules", pattern))
		}
		RouteAccessRules[pattern] = supportLearningRouteRule
		if _, taken := routeDescriptions[pattern]; taken {
			panic(fmt.Sprintf("route %s has two descriptions", pattern))
		}
		routeDescriptions[pattern] = description
	}
	routeGroupsInReadmeOrder = append(routeGroupsInReadmeOrder, routeGroupSupportLearning)
}
