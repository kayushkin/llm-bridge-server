package projects

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// A session team is a chat and everything working under it: chats it started,
// forked or split off, chats it took over by writing to them as their manager,
// and the sessions its agents run. A person who sets one chat to run many
// others then sees one row for the whole of it.
//
// Nobody files a session under a team. Who leads a chat is worked out from
// records each time it is read, strongest first (SessionTeamLinkBases), so a
// link always says what it rests on and a person's word undoes it
// (session_team_decisions). The model is asked only about a chat no record
// places, and its answer below session teams' odds is a question, not a link.

// What puts a session under its lead, the strongest first. Where two name
// different leads, the earlier one in this list stands.
const (
	// SessionTeamLinkByAPerson: a person said so.
	SessionTeamLinkByAPerson = "person"
	// SessionTeamLinkRunBy: the lead's agent started the session and drives it.
	SessionTeamLinkRunBy = "run_by"
	// SessionTeamLinkRecruited: the lead wrote to the chat, more than once, as
	// the one that manages it.
	SessionTeamLinkRecruited = "recruited"
	// SessionTeamLinkOpenedBy: the lead's agent wrote the chat's first message.
	SessionTeamLinkOpenedBy = "opened_by"
	// SessionTeamLinkStartedByButton: a button in the lead started the chat.
	SessionTeamLinkStartedByButton = "started_by_button"
	// SessionTeamLinkForkedFrom: the chat is a fork of the lead.
	SessionTeamLinkForkedFrom = "forked_from"
	// SessionTeamLinkJudged: no record says so; a model read both and was sure.
	SessionTeamLinkJudged = "judged"
)

// SessionTeamLinkBases lists every basis, the strongest first.
var SessionTeamLinkBases = []string{SessionTeamLinkByAPerson, SessionTeamLinkRunBy, SessionTeamLinkRecruited, SessionTeamLinkOpenedBy,
	SessionTeamLinkStartedByButton, SessionTeamLinkForkedFrom, SessionTeamLinkJudged}

// What a session does for its team, as the model names it.
const (
	SessionTeamRoleLead     = "lead"
	SessionTeamRoleWorker   = "worker"
	SessionTeamRolePipeline = "pipeline"
	SessionTeamRoleWatcher  = "watcher"
	SessionTeamRoleReview   = "review"
	SessionTeamRoleSolo     = "solo"
)

// SessionTeamRoles lists every role.
var SessionTeamRoles = []string{SessionTeamRoleLead, SessionTeamRoleWorker, SessionTeamRolePipeline, SessionTeamRoleWatcher, SessionTeamRoleReview, SessionTeamRoleSolo}

// Why a member counts as finished.
const (
	// SessionFinishedPutAway: it is in the Archive folder.
	SessionFinishedPutAway = "put_away"
	// SessionFinishedEnded: a session an agent ran, whose run ended.
	SessionFinishedEnded = "ended"
	// SessionFinishedJudged: a model read that its work is done, nobody has
	// written in it since, and it has been quiet.
	SessionFinishedJudged = "judged"
)

// managingMessagesThatRecruit is how many messages must open by saying the
// writer manages the chat before the chat counts as recruited. In the one run
// measured (December 2026), the three chats a lead really ran got 31 to 53
// such messages each, and a chat it only kept informed got three.
const managingMessagesThatRecruit = 4

// sessionsOfItsOwnThatMakeALead is how many sessions a chat must have under it
// for another lead's messages not to recruit it: it is a lead the other one
// writes to. In the same run that chat had 17; the recruited ones had none.
const sessionsOfItsOwnThatMakeALead = 5

// sessionFinishedAfterQuiet is how long a chat judged finished must have been
// left alone before it is shown as finished.
const sessionFinishedAfterQuiet = time.Hour

// sessionTeamsWindow is how far back a session still counts toward a team
// once it is put away.
const sessionTeamsWindow = 14 * 24 * time.Hour

// What llm-bridge-server calls a session an agent or a program started.
const bridgeSessionTypeAutonomous = "autonomous"

// SessionTeamLink is who a session works for, and what says so.
type SessionTeamLink struct {
	LeadSessionID string `json:"lead_session_id"`
	// Basis is one of session_team_link_bases.
	Basis string `json:"basis"`
	// EventID is the message the link rests on, 0 for a link no message made.
	EventID int64 `json:"event_id"`
	// Words open that message; for a judged link they are the model's reason.
	Words string `json:"words"`
	// Confidence is the model's odds, 0 on a link a record makes.
	Confidence float64 `json:"confidence"`
	// DecidedBy is the person, on a link one made.
	DecidedBy string `json:"decided_by"`
	// At is when the session came under the lead, in unix seconds.
	At int64 `json:"at"`
}

// SessionTeamMember is one session of a team, its lead included.
type SessionTeamMember struct {
	SessionID string `json:"session_id"`
	// Name is the chat's own name; for a session an agent runs, what the
	// model calls its work, once it has read it.
	Name string `json:"name"`
	// IsChat is true for a chat a person can talk in, false for a session an
	// agent runs.
	IsChat bool `json:"is_chat"`
	// Link is how it came under its lead; empty on the lead of the team.
	Link SessionTeamLink `json:"link"`
	// Role is one of session_team_roles.
	Role string `json:"role"`
	// DoingNow is one line of what it is doing, "" when nothing says.
	DoingNow string `json:"doing_now"`
	State    string `json:"state"`
	// Working is true while it has work in flight.
	Working bool `json:"working"`
	// WaitsOnAPerson is true while it has an open question or permission.
	WaitsOnAPerson bool `json:"waits_on_a_person"`
	Finished       bool `json:"finished"`
	// FinishedBecause is put_away, ended or judged; "" when not finished.
	FinishedBecause string `json:"finished_because"`
	PutAway         bool   `json:"put_away"`
	MachineName     string `json:"machine_name"`
	// SpendUSD is at list price, its helpers' included.
	SpendUSD float64 `json:"spend_usd"`
	// Helpers are the sessions working under it that are not members
	// themselves, at every depth.
	Helpers        int   `json:"helpers"`
	HelpersWorking int   `json:"helpers_working"`
	CreatedAt      int64 `json:"created_at"`
	UpdatedAt      int64 `json:"updated_at"`
}

// SessionTeam is a lead and the sessions under it.
type SessionTeam struct {
	Lead SessionTeamMember `json:"lead"`
	// OpeningRequest is the first message a person wrote in the lead.
	OpeningRequest string `json:"opening_request"`
	// Members are the sessions under the lead, oldest first.
	Members []SessionTeamMember `json:"members"`
}

// SessionTeamQuestion is a chat the model thinks belongs to a team, at odds
// too low to put it there.
type SessionTeamQuestion struct {
	SessionID     string  `json:"session_id"`
	LeadSessionID string  `json:"lead_session_id"`
	LeadName      string  `json:"lead_name"`
	Confidence    float64 `json:"confidence"`
	Why           string  `json:"why"`
}

// SessionTeams is the answer of GET /session-teams.
type SessionTeams struct {
	Teams     []SessionTeam         `json:"teams"`
	Questions []SessionTeamQuestion `json:"questions"`
	// FinishedSessionIDs are the chats in no team whose work is judged done
	// and that nobody has put away.
	FinishedSessionIDs []string `json:"finished_session_ids"`
	// LastPass is the newest look a model took at the open chats, null before
	// the first.
	LastPass *SessionTeamPass `json:"last_pass"`
}

// saysItManages matches the ways one session's agent tells another chat that
// it manages it, in the first words of a message.
var saysItManages = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(this is|i am|i'm) (the|your) (managing|lead|coordinating) (session|chat|agent)\b`),
	regexp.MustCompile(`(?i)\bi (now |will |am going to )?(manage|lead|coordinate|run) (you|this chat|this session|your work)\b`),
}

// openingWordsKept is how much of a session's message to another is kept, and
// how much of it is read for saying that the writer manages the chat.
const openingWordsKept = 300

// saysTheWriterManagesIt says whether a message opens by claiming to manage
// the chat it was sent to.
func saysTheWriterManagesIt(text string) bool {
	opening := firstCharacters(strings.TrimSpace(text), openingWordsKept)
	for _, pattern := range saysItManages {
		if pattern.MatchString(opening) {
			return true
		}
	}
	return false
}

// sessionTeamRecords is everything the links are worked out from.
type sessionTeamRecords struct {
	sessions map[string]BridgeTeamSession
	// messages are, by who received them, what other sessions wrote to it.
	messages map[string][]sessionMessagesFrom
	// decisions are the newest a person made of each session and lead.
	decisions  map[string][]SessionTeamDecision
	judgements map[string]sessionTeamJudgement
	// lastWrittenAt is when anyone last wrote in a chat.
	lastWrittenAt map[string]int64
}

// sessionMessagesFrom is what one session wrote to another, added up.
type sessionMessagesFrom struct {
	WrittenBySessionID string
	Messages           int
	// Managing counts those that say the writer manages the chat, and
	// FirstManaging is the first of them.
	Managing      int
	FirstManaging sessionToSessionMessage
	// Opening is the chat's first message, nil when another wrote that.
	Opening *sessionToSessionMessage
}

// sessionTeamsReader works out teams from one reading of the records.
type sessionTeamsReader struct {
	records sessionTeamRecords
	// linkFromConfidence is the odds from which the model's word is a link.
	linkFromConfidence float64
	now                time.Time
	// shownAsATeam is a lead to treat as open and a team whatever its
	// members, so the page of a team that ended can be read; "" for none.
	shownAsATeam string

	links map[string]SessionTeamLink
}

// possibleLinks lists what each basis says of a session, the strongest first.
// It leaves out a lead a person ruled out, and one no longer on record.
func (reader *sessionTeamsReader) possibleLinks(session BridgeTeamSession) []SessionTeamLink {
	ruledOut := map[string]bool{}
	var links []SessionTeamLink
	var byAPerson SessionTeamDecision
	for _, decision := range reader.records.decisions[session.SessionID] {
		switch decision.Answer {
		case SessionTeamAnswerNotPartOf:
			ruledOut[decision.LeadSessionID] = true
		case SessionTeamAnswerPartOf:
			if decision.Number > byAPerson.Number {
				byAPerson = decision
			}
		}
	}
	add := func(link SessionTeamLink) {
		_, onRecord := reader.records.sessions[link.LeadSessionID]
		if link.LeadSessionID != session.SessionID && onRecord && !ruledOut[link.LeadSessionID] {
			links = append(links, link)
		}
	}
	add(SessionTeamLink{LeadSessionID: byAPerson.LeadSessionID, Basis: SessionTeamLinkByAPerson, DecidedBy: byAPerson.DecidedBy, At: byAPerson.DecidedAt})
	add(SessionTeamLink{LeadSessionID: session.ManagerSessionID, Basis: SessionTeamLinkRunBy, At: session.CreatedAt.Unix()})
	messages := reader.records.messages[session.SessionID]
	var recruiter *sessionMessagesFrom
	for index, from := range messages {
		if from.Managing >= managingMessagesThatRecruit && (recruiter == nil || from.Managing > recruiter.Managing) {
			recruiter = &messages[index]
		}
	}
	if recruiter != nil {
		first := recruiter.FirstManaging
		add(SessionTeamLink{LeadSessionID: recruiter.WrittenBySessionID, Basis: SessionTeamLinkRecruited, EventID: first.EventID, Words: first.OpeningWords, At: first.SentAt})
	}
	for _, from := range messages {
		if from.Opening != nil {
			add(SessionTeamLink{LeadSessionID: from.WrittenBySessionID, Basis: SessionTeamLinkOpenedBy, EventID: from.Opening.EventID, Words: from.Opening.OpeningWords, At: from.Opening.SentAt})
		}
	}
	add(SessionTeamLink{LeadSessionID: session.StartedByButtonInSessionID, Basis: SessionTeamLinkStartedByButton, At: session.CreatedAt.Unix()})
	add(SessionTeamLink{LeadSessionID: session.ForkedFromSessionID, Basis: SessionTeamLinkForkedFrom, At: session.CreatedAt.Unix()})
	if judgement := reader.records.judgements[session.SessionID]; judgement.Confidence >= reader.linkFromConfidence {
		add(SessionTeamLink{LeadSessionID: judgement.LeadSessionID, Basis: SessionTeamLinkJudged, Words: judgement.Why, Confidence: judgement.Confidence, At: judgement.JudgedAt})
	}
	return links
}

// link works out who every session works for. The strongest links go in first,
// and a link that would put a session under itself is left out, so of a ring
// of claims the weakest gives way.
func (reader *sessionTeamsReader) link() {
	possible := map[string][]SessionTeamLink{}
	sessionIDs := make([]string, 0, len(reader.records.sessions))
	recordedUnder := map[string]int{}
	for sessionID, session := range reader.records.sessions {
		sessionIDs = append(sessionIDs, sessionID)
		possible[sessionID] = reader.possibleLinks(session)
		for _, link := range possible[sessionID] {
			if link.Basis != SessionTeamLinkRecruited && link.Basis != SessionTeamLinkJudged {
				if session.ControlledBy != msg.ControlledByHarness {
					recordedUnder[link.LeadSessionID]++
				}
				break
			}
		}
	}
	sort.Strings(sessionIDs)
	reader.links = map[string]SessionTeamLink{}
	for _, basis := range SessionTeamLinkBases {
		for _, sessionID := range sessionIDs {
			if reader.links[sessionID].LeadSessionID != "" {
				continue
			}
			for _, link := range possible[sessionID] {
				// A chat that runs sessions of its own is a lead another
				// lead writes to, not its member, until a person says so.
				if link.Basis != basis || (basis == SessionTeamLinkRecruited && recordedUnder[sessionID] >= sessionsOfItsOwnThatMakeALead) || reader.isUnder(link.LeadSessionID, sessionID) {
					continue
				}
				reader.links[sessionID] = link
				break
			}
		}
	}
}

// isUnder says whether a session is another, or works for it at any depth.
func (reader *sessionTeamsReader) isUnder(sessionID, leadSessionID string) bool {
	for sessionID != "" {
		if sessionID == leadSessionID {
			return true
		}
		sessionID = reader.links[sessionID].LeadSessionID
	}
	return false
}

// topLead is the highest session above this one, or itself, that is a chat
// nobody has put away: the row a team stands under. "" when there is none.
func (reader *sessionTeamsReader) topLead(sessionID string) string {
	top := ""
	for above := sessionID; above != ""; above = reader.links[above].LeadSessionID {
		session := reader.records.sessions[above]
		if (session.Type == bridgeSessionTypeInteractive && !session.PutAway) || above == reader.shownAsATeam {
			top = above
		}
		if above == reader.shownAsATeam {
			break
		}
	}
	return top
}

// finished is whether a session's work is done, and what says so.
func (reader *sessionTeamsReader) finished(session BridgeTeamSession) (bool, string) {
	switch {
	case session.Working || session.WaitsOnAPerson:
		return false, ""
	case session.PutAway:
		return true, SessionFinishedPutAway
	case session.Type != bridgeSessionTypeInteractive:
		if session.Ended {
			return true, SessionFinishedEnded
		}
		return false, ""
	}
	for _, decision := range reader.records.decisions[session.SessionID] {
		if decision.Answer == SessionTeamAnswerNotFinished {
			return false, ""
		}
	}
	judgement := reader.records.judgements[session.SessionID]
	if judgement.Finished && reader.records.lastWrittenAt[session.SessionID] <= judgement.ConfirmedAt && reader.now.Sub(session.UpdatedAt) >= sessionFinishedAfterQuiet {
		return true, SessionFinishedJudged
	}
	return false, ""
}

// member is a session as its team shows it, without its helpers.
func (reader *sessionTeamsReader) member(session BridgeTeamSession) SessionTeamMember {
	judgement := reader.records.judgements[session.SessionID]
	member := SessionTeamMember{SessionID: session.SessionID, Name: session.DisplayName, IsChat: session.Type == bridgeSessionTypeInteractive,
		Link: reader.links[session.SessionID], Role: judgement.Role, DoingNow: judgement.DoingNow, State: session.State, Working: session.Working,
		WaitsOnAPerson: session.WaitsOnAPerson, PutAway: session.PutAway, MachineName: session.MachineName, SpendUSD: session.SpendUSD,
		CreatedAt: session.CreatedAt.Unix(), UpdatedAt: session.UpdatedAt.Unix()}
	if !member.IsChat && judgement.Title != "" {
		member.Name = judgement.Title
	}
	// A session under a lead is at least a worker, whatever it was called
	// while it stood alone.
	if member.Role == "" || member.Role == SessionTeamRoleSolo {
		member.Role = SessionTeamRoleWorker
	}
	member.Finished, member.FinishedBecause = reader.finished(session)
	return member
}

// isMember says whether a session under a lead has a row of its own in the
// team. A chat always does, at any depth; a session an agent runs does when
// the lead itself runs it. The rest are helpers of whoever runs them, and so
// is a harness's own subagent, which is a part of its parent's turn.
func (reader *sessionTeamsReader) isMember(session BridgeTeamSession, lead string) bool {
	switch session.Type {
	case bridgeSessionTypeInteractive:
		return true
	case bridgeSessionTypeAutonomous:
		return session.ControlledBy != msg.ControlledByHarness && reader.links[session.SessionID].LeadSessionID == lead
	}
	return false
}

// sessionTeamRows are the rows of one team by session id, the lead's among
// them.
type sessionTeamRows map[string]*SessionTeamMember

// rowsByLead gives every session under a lead a row in the lead's team, or
// adds it to the row of whoever runs it.
func (reader *sessionTeamsReader) rowsByLead() map[string]sessionTeamRows {
	byLead := map[string]sessionTeamRows{}
	helpers := map[string]string{}
	for sessionID, session := range reader.records.sessions {
		lead := reader.topLead(sessionID)
		if lead == "" {
			continue
		}
		if byLead[lead] == nil {
			leading := reader.member(reader.records.sessions[lead])
			leading.Role, leading.Link = SessionTeamRoleLead, SessionTeamLink{}
			byLead[lead] = sessionTeamRows{lead: &leading}
		}
		switch {
		case sessionID == lead:
		case reader.isMember(session, lead):
			member := reader.member(session)
			byLead[lead][sessionID] = &member
		default:
			helpers[sessionID] = lead
		}
	}
	for sessionID, lead := range helpers {
		runBy := reader.links[sessionID].LeadSessionID
		for byLead[lead][runBy] == nil {
			runBy = reader.links[runBy].LeadSessionID
		}
		row, helper := byLead[lead][runBy], reader.records.sessions[sessionID]
		row.Helpers++
		row.SpendUSD += helper.SpendUSD
		if helper.Working {
			row.HelpersWorking++
		}
	}
	return byLead
}

// team makes a team of a lead's rows, its members oldest first.
func (rows sessionTeamRows) team(lead string) SessionTeam {
	team := SessionTeam{Lead: *rows[lead], Members: []SessionTeamMember{}}
	for sessionID, member := range rows {
		if sessionID != lead {
			team.Members = append(team.Members, *member)
		}
	}
	sort.Slice(team.Members, func(i, j int) bool {
		if team.Members[i].CreatedAt != team.Members[j].CreatedAt {
			return team.Members[i].CreatedAt < team.Members[j].CreatedAt
		}
		return team.Members[i].SessionID < team.Members[j].SessionID
	})
	return team
}

// worthARowOfItsOwn says whether a team is drawn as one: two of its members
// are still at work, or one is that is a chat and the lead had another. One
// helper under a chat is no team.
func (team SessionTeam) worthARowOfItsOwn() bool {
	atWork, chatsAtWork := 0, 0
	for _, member := range team.Members {
		if member.Finished {
			continue
		}
		atWork++
		if member.IsChat {
			chatsAtWork++
		}
	}
	return atWork >= 2 || (chatsAtWork == 1 && len(team.Members) >= 2)
}

// teams are the teams worth a row of their own, and the one asked for.
func (reader *sessionTeamsReader) teams() []SessionTeam {
	var teams []SessionTeam
	for lead, rows := range reader.rowsByLead() {
		if team := rows.team(lead); lead == reader.shownAsATeam || team.worthARowOfItsOwn() {
			teams = append(teams, team)
		}
	}
	sort.Slice(teams, func(i, j int) bool { return teams[i].Lead.SessionID < teams[j].Lead.SessionID })
	return teams
}

// questions are the chats the model would put under a lead at odds too low to
// do it, in no order but their ids'.
func (reader *sessionTeamsReader) questions(askFromConfidence float64) []SessionTeamQuestion {
	questions := []SessionTeamQuestion{}
	for sessionID, judgement := range reader.records.judgements {
		session, onRecord := reader.records.sessions[sessionID]
		lead, leadOnRecord := reader.records.sessions[judgement.LeadSessionID]
		if !onRecord || !leadOnRecord || session.PutAway || lead.PutAway || reader.links[sessionID].LeadSessionID != "" {
			continue
		}
		if judgement.Confidence < askFromConfidence || judgement.Confidence >= reader.linkFromConfidence || reader.isUnder(lead.SessionID, sessionID) {
			continue
		}
		if slices.ContainsFunc(reader.records.decisions[sessionID], func(decision SessionTeamDecision) bool {
			return decision.Answer == SessionTeamAnswerNotPartOf && decision.LeadSessionID == lead.SessionID
		}) {
			continue
		}
		if finished, _ := reader.finished(session); finished {
			continue
		}
		questions = append(questions, SessionTeamQuestion{SessionID: sessionID, LeadSessionID: lead.SessionID, LeadName: lead.DisplayName,
			Confidence: judgement.Confidence, Why: judgement.Why})
	}
	sort.Slice(questions, func(i, j int) bool { return questions[i].SessionID < questions[j].SessionID })
	return questions
}

// finishedOutsideTeams are the chats judged finished that no team holds.
func (reader *sessionTeamsReader) finishedOutsideTeams(teams []SessionTeam) []string {
	inATeam := map[string]bool{}
	for _, team := range teams {
		inATeam[team.Lead.SessionID] = true
		for _, member := range team.Members {
			inATeam[member.SessionID] = true
		}
	}
	finishedChats := []string{}
	for sessionID, session := range reader.records.sessions {
		if finished, because := reader.finished(session); finished && because == SessionFinishedJudged && !inATeam[sessionID] {
			finishedChats = append(finishedChats, sessionID)
		}
	}
	sort.Strings(finishedChats)
	return finishedChats
}
