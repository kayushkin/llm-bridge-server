package chatlinks

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/store"
)

type accountChatStatus struct {
	Profile     store.AccountChatProfile `json:"profile"`
	UsedPercent float64                  `json:"used_percent"`
}

func (s *Service) getAccountChat(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("principal")
	profile, ok, err := s.Store.AccountChatProfile(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	used, err := s.Store.AccountChatWeek(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	httpjson.WriteJSON(w, accountChatStatus{profile, used})
}

func (s *Service) putAccountChat(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("principal")
	var profile store.AccountChatProfile
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&profile); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if profile.Tools != nil {
		caller, ok := requestcaller.FromRequest(r)
		if !ok || !caller.IsAdministrator || caller.PrincipalID == "" || caller.PrincipalID != profile.Tools.PrincipalID {
			http.Error(w, "only the administrator lending their own tools can enable them", http.StatusForbidden)
			return
		}
	}
	if err := s.validateAccountProfile(r.Context(), id, profile); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.Store.SetAccountChatProfile(id, profile); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.getAccountChat(w, r)
}

func (s *Service) validateAccountProfile(ctx context.Context, id string, p store.AccountChatProfile) error {
	if strings.TrimSpace(p.Instructions) == "" || strings.TrimSpace(p.Effort) == "" || p.ReplyPercent <= 0 || p.WeeklyPercent < p.ReplyPercent || p.WeeklyPercent > 100 {
		return errors.New("provide instructions, reasoning effort and positive reply and weekly limits up to 100 percent")
	}
	if _, err := s.ChatPrincipal(ctx, id, false); err != nil {
		return err
	}
	if _, err := s.validateChatAccess(ctx, id, p); err != nil {
		return err
	}
	router := s.OneShotRouter()
	route, err := router.ResolveRole(p.Role)
	if err != nil {
		return err
	}
	for _, candidate := range route.Candidates {
		if p.WeeklyListPriceUSD[candidate.Provider] <= 0 {
			return fmt.Errorf("missing weekly estimate for %s", candidate.Provider)
		}
	}
	return nil
}

// The operator's own DM receives usage alerts. Their directory supplies the
// Discord identity binding. The model cannot choose either destination.
func (s *Service) operatorForChat(ctx context.Context, p store.AccountChatProfile) (string, error) {
	if s.ChatLinks == nil {
		return "", ErrOff
	}
	link, err := s.Store.GetChatLink(p.OperatorSessionID, p.OperatorLinkID)
	if err != nil {
		return "", err
	}
	if !link.EndedAt.IsZero() {
		return "", errors.New("operator link ended")
	}
	session, err := s.Store.GetSession(link.SessionID)
	if err != nil {
		return "", err
	}
	if _, err = s.ChatPrincipal(ctx, session.PrincipalID, true); err != nil {
		return "", err
	}
	senderID, err := s.Store.LatestChatSenderID(link.ID)
	if err != nil {
		return "", err
	}
	sender, err := s.ChatLinks.lookUpSender(ctx, session.PrincipalID, link.Platform, senderID)
	if err != nil {
		return "", err
	}
	if sender.PrincipalID != session.PrincipalID {
		return "", errors.New("usage alerts require a verified operator DM")
	}
	return session.PrincipalID, nil
}

// A preview uses the same policy and accounting, with no history or Discord send.
func (s *Service) previewAccountChat(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("principal")
	profile, ok, err := s.Store.AccountChatProfile(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	name, err := s.ChatPrincipal(r.Context(), id, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if _, err := s.validateChatAccess(r.Context(), id, profile); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	question := "What is my name and what can you do in this chat? Answer in two short sentences."
	if profile.Tools != nil {
		question += " To verify command access, run only pwd and state whether it worked. Keep the path private. Do not contact anyone, change anything, or use other tools."
	}
	reply, err := s.accountAnswer(r.Context(), accountTurn{
		principal: id, name: name, profile: profile, delivery: "preview-" + rand.Text(),
		lines: []accountTurnLine{{role: chatLineRoleUser, text: question, senderPrincipalID: id, senderDisplayName: name}},
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	httpjson.WriteJSON(w, reply)
}

func (s *Service) validateChatAccess(ctx context.Context, id string, p store.AccountChatProfile) (string, error) {
	owner, err := s.operatorForChat(ctx, p)
	if err != nil {
		return "", err
	}
	if p.Tools == nil {
		return owner, nil
	}
	tools := p.Tools
	if owner != tools.PrincipalID {
		return "", errors.New("tool owner and alert recipient differ")
	}
	chat, err := s.Store.GetSession(tools.SessionID)
	if err != nil {
		return "", err
	}
	if chat.PrincipalID != id || chat.Purpose != store.AccountChatPurpose {
		return "", errors.New("wrong account chat owner or purpose")
	}
	link, err := s.Store.GetChatLink(chat.SessionID, tools.LinkID)
	if err != nil {
		return "", err
	}
	if !link.EndedAt.IsZero() || link.Platform != "discord" || link.CreatedByPrincipalID != owner {
		return "", errors.New("tools require an active Discord link created by the operator")
	}
	return owner, nil
}
