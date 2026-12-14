package sessions

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// Repository homes and open chats, for placement by first message. Each
// repository has a home machine where its sessions run, so that its work
// happens in one copy and two sessions on two machines do not each change a
// copy of their own. A session the first message reads as working on a
// repository goes to that repository's home, and one that continues an open
// chat goes beside it; only when that machine cannot take the session does
// placement fall back to the needs, and then the agent is told.

// repositoriesForPlacement reads every live (not retired) repository from
// repo-store.
func (s *Service) repositoriesForPlacement() ([]RepositoryForPlacement, error) {
	if s.Repositories == nil {
		return nil, errors.New("this server was built without repo-store's list of repositories")
	}
	return s.Repositories()
}

// openChatsForPlacement is the chats whose brief changed in the last
// openChatsLookback, newest first, other than sess itself: the person's own
// chats when sess has a principal. A chat is a top-level interactive session
// with a brief.
func (s *Service) openChatsForPlacement(sess *store.Session) ([]openChat, error) {
	views, err := s.Store.ListSessionBriefs(store.SessionBriefFilter{
		OwnedByPrincipalID: sess.PrincipalID,
		UpdatedSince:       time.Now().Add(-openChatsLookback),
		Limit:              openChatsShown * 2,
	})
	if err != nil {
		return nil, fmt.Errorf("list the session briefs: %w", err)
	}
	machines := map[string]*msg.Machine{}
	chats := []openChat{}
	for _, view := range views {
		if len(chats) == openChatsShown {
			break
		}
		if view.Brief == nil || view.Brief.SessionID == sess.SessionID {
			continue
		}
		chat, isChat, err := s.openChatOf(*view.Brief, machines)
		if err != nil {
			return nil, err
		}
		if isChat {
			chats = append(chats, chat)
		}
	}
	return chats, nil
}

// openChatOf is the brief's session as an open chat, or false when that
// session is not a top-level chat on a machine.
func (s *Service) openChatOf(brief msg.SessionBrief, machines map[string]*msg.Machine) (openChat, bool, error) {
	chat, err := s.Store.GetSession(brief.SessionID)
	if err != nil {
		return openChat{}, false, fmt.Errorf("read session %s: %w", brief.SessionID, err)
	}
	if chat.Type != msg.SessionTypeInteractive || chat.ManagerSessionID != "" || chat.InstanceID == "" {
		return openChat{}, false, nil
	}
	instance, err := s.HarnessStore().GetInstance(chat.InstanceID)
	if err != nil {
		return openChat{}, false, fmt.Errorf("read instance %s of session %s: %w", chat.InstanceID, chat.SessionID, err)
	}
	machine, err := s.cachedMachine(instance.MachineID, machines)
	if err != nil {
		return openChat{}, false, err
	}
	return openChat{sessionID: chat.SessionID, machineID: machine.ID, machineName: machine.Name,
		goal: brief.OverallGoal, currentStep: brief.CurrentStep}, true, nil
}

// cachedMachine reads a machine from harness-store once per placement.
func (s *Service) cachedMachine(machineID string, machines map[string]*msg.Machine) (*msg.Machine, error) {
	if machine, ok := machines[machineID]; ok {
		return machine, nil
	}
	machine, err := s.HarnessStore().GetMachine(machineID)
	if err != nil {
		return nil, fmt.Errorf("read machine %s: %w", machineID, err)
	}
	machines[machineID] = machine
	return machine, nil
}

// placementRepositoriesOf is each named repository with its home machine: the
// one repo-store records, or this server's own machine when it records none.
// A home harness-store no longer has keeps its id and shows the id as its
// name; placement then finds no instance there and falls back.
func (s *Service) placementRepositoriesOf(repositoryIDs []int64, repositories []RepositoryForPlacement) ([]msg.PlacementRepository, error) {
	if len(repositoryIDs) == 0 {
		return nil, nil
	}
	byID := make(map[int64]RepositoryForPlacement, len(repositories))
	for _, repository := range repositories {
		byID[repository.ID] = repository
	}
	serverMachine, err := s.serverMachine()
	if err != nil {
		return nil, err
	}
	placed := make([]msg.PlacementRepository, 0, len(repositoryIDs))
	for _, id := range repositoryIDs {
		repository := byID[id]
		home := msg.PlacementRepository{RepoID: id, Name: repository.Name,
			HomeMachineID: serverMachine.ID, HomeMachineName: serverMachine.Name}
		if repository.HomeMachineID != "" {
			home.HomeMachineID, home.HomeMachineName = repository.HomeMachineID, repository.HomeMachineID
			machine, err := s.HarnessStore().GetMachine(repository.HomeMachineID)
			switch {
			case err == nil:
				home.HomeMachineName = machine.Name
			case !errors.Is(err, sql.ErrNoRows):
				return nil, fmt.Errorf("read home machine %s of %s: %w", repository.HomeMachineID, repository.Name, err)
			}
		}
		placed = append(placed, home)
	}
	return placed, nil
}

// serverMachine is this server's own machine: the one harness-store reaches
// by transport local.
func (s *Service) serverMachine() (msg.Machine, error) {
	machines, err := s.HarnessStore().ListMachines()
	if err != nil {
		return msg.Machine{}, fmt.Errorf("list the machines: %w", err)
	}
	for _, machine := range machines {
		if machine.Transport == msg.TransportLocal {
			return machine, nil
		}
	}
	return msg.Machine{}, errors.New("harness-store has no machine of transport local, so this server's own machine is unknown")
}

// relatedChatsOf is each named open chat, in the model's order.
func relatedChatsOf(sessionIDs []string, chats []openChat) []msg.PlacementRelatedSession {
	byID := make(map[string]openChat, len(chats))
	for _, chat := range chats {
		byID[chat.sessionID] = chat
	}
	related := make([]msg.PlacementRelatedSession, 0, len(sessionIDs))
	for _, id := range sessionIDs {
		chat := byID[id]
		related = append(related, msg.PlacementRelatedSession{SessionID: id, MachineID: chat.machineID,
			MachineName: chat.machineName, Goal: chat.goal})
	}
	if len(related) == 0 {
		return nil
	}
	return related
}

// placementNoteForAgent is what the session's agent is told about where it
// runs, or "" when there is nothing to tell.
func placementNoteForAgent(placement msg.SessionPlacement, targetWhyNot string) string {
	var paragraphs []string
	if placement.AwayFromHome {
		home := placement.Repositories[0]
		why := targetWhyNot
		if why == "" {
			why = home.HomeMachineName + " could not take it"
		}
		paragraphs = append(paragraphs, fmt.Sprintf("This session works on the repository `%s`, whose home machine is %s: its sessions run there so that its work happens in one copy. %s, so this session runs on %s instead, and the copy of `%s` here may differ from the one on %s. Before you change anything, run `git fetch` and compare this copy with `origin`, and say what differs. Work on a branch, push it before you finish, and say in your final reply that the work was done away from the home machine, so it can be landed from there.",
			home.Name, home.HomeMachineName, capitalized(why), placement.MachineName, home.Name, home.HomeMachineName))
	}
	if len(placement.RelatedSessions) > 0 {
		var lines []string
		for _, chat := range placement.RelatedSessions {
			where := "on this machine"
			if chat.MachineID != placement.MachineID {
				where = fmt.Sprintf("on %s, so its uncommitted changes are not here", chat.MachineName)
			}
			lines = append(lines, fmt.Sprintf("- %s, %s: %s", chat.SessionID, where, oneLine(chat.Goal, 300)))
		}
		paragraphs = append(paragraphs, "Other open chats already work on this or something close to it:\n"+strings.Join(lines, "\n")+
			"\nRead each with `bridge-sessions show <id>` before you start, and do not redo work they have done or are doing.")
	}
	return strings.Join(paragraphs, "\n\n")
}

// capitalized starts text with a capital letter, for a reason that opens a
// sentence.
func capitalized(text string) string {
	if text == "" {
		return text
	}
	runes := []rune(text)
	return strings.ToUpper(string(runes[0])) + string(runes[1:])
}
