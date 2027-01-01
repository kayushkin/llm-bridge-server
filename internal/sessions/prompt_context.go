package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/agents"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// harnessesThatReadTheirOwnPromptFile are the harnesses that load a prompt
// file from the working directory and its ancestors without being told to,
// with the file they load. Everything else gets the prompt injected.
//
// This seeds agent-store's prompt_harness_deliveries and nothing reads it
// after that: the row is the truth, and the Files page edits it. jig is here
// because it launches the `claude` binary.
var harnessesThatReadTheirOwnPromptFile = map[msg.Harness]string{
	msg.HarnessClaudeCode: "CLAUDE.md",
	msg.HarnessJig:        "CLAUDE.md",
}

// SyncPromptHarnessDeliveries makes sure every harness the bridge knows has a
// delivery row, without touching a row that already exists. agent-store
// refuses to resolve a prompt for a harness with no row, so a harness added
// to msg.AllHarnesses gets one here on the next start.
func (s *Service) SyncPromptHarnessDeliveries() {
	if s.AgentStore() == nil {
		return
	}
	for _, harness := range msg.AllHarnesses {
		delivery := agents.PromptHarnessDelivery{Harness: string(harness), Delivery: agents.PromptDeliveryInject, Note: "recorded at bridge start: the bridge injects the prompt"}
		if nativeFile, ok := harnessesThatReadTheirOwnPromptFile[harness]; ok {
			delivery.Delivery = agents.PromptDeliveryNativeFile
			delivery.NativeRelativePath = nativeFile
			delivery.Note = "recorded at bridge start: this harness reads " + nativeFile + " itself"
		}
		if err := s.AgentStore().RecordPromptHarnessDeliveryIfAbsent(delivery); err != nil {
			log.Printf("[context] record prompt delivery for %s: %v", harness, err)
		}
	}
}

// InjectPromptContext puts the host prompt, the prompt of every project the
// session's working directory sits in, the context sections its card's tags
// select, the character a person's chat speaks as with its notes
// (session_persona.go) and the chat's project context into the session's
// HarnessConfig. agent-store decides what that
// is, per harness: a harness that reads a rendered file itself is given only
// what that file does not already carry, so no harness gets the same text
// twice and none gets less than the others.
//
// Where it goes depends on the same delivery row. An inject harness has no
// prompt of its own, so the text is its whole system_prompt. A native_file
// harness already has one — Claude Code's own, plus the file it reads — and
// the text is an addition to it, so it goes in append_system_prompt: put in
// system_prompt it would replace Claude Code's default prompt outright.
//
// A caller that set system_prompt chose the whole prompt, and a caller that
// set the key this would write chose that key's text; either wins. Mutation
// is in-memory only (not persisted) so an edit to a section, or to the card's
// tags, reaches the next conversation. A resumed one keeps the prompt it was
// first started with.
func (s *Service) InjectPromptContext(ctx context.Context, sess *store.Session, inst *msg.Instance) {
	if sess == nil || s.AgentStore() == nil {
		return
	}
	workDir, _ := harness.WorkingDirForSession(sess, inst)
	contextTags, err := s.sessionContextTags(ctx, sess)
	if err != nil {
		// Loud, and the session still starts, as below.
		log.Printf("[context] ERROR session %s starts WITHOUT its card's context sections: %v", sess.SessionID, err)
	}
	persona, err := s.personaForStart(sess)
	if err != nil {
		log.Printf("[persona] ERROR session %s starts as nobody: %v", sess.SessionID, err)
	}
	contextTags = persona.contextTags(contextTags)

	res, err := s.AgentStore().ResolveContext(string(sess.Harness), workDir, contextTags)
	if err != nil {
		// Loud, and the session still starts: a session with no host prompt
		// is degraded, a session that cannot start is an outage.
		log.Printf("[context] ERROR session %s starts WITHOUT the host prompt: resolve for harness %q: %v", sess.SessionID, sess.Harness, err)
		return
	}
	if sess.CardID != "" {
		log.Printf("[context] session %s card %s tags %q in %q: context sections %s", sess.SessionID, sess.CardID, contextTags, workDir, describeMatchedContextSections(res))
	}
	prompt := withSectionAfter(res.Content, s.personaNotesOfSession(ctx, sess, persona))
	content := withSectionAfter(withPlacementNote(prompt, s.placementNoteOfSession(sess.SessionID)), s.projectContextOfSession(sess))
	if content == "" {
		return
	}

	var cfg map[string]json.RawMessage
	if len(sess.HarnessConfig) > 0 {
		if err := json.Unmarshal(sess.HarnessConfig, &cfg); err != nil {
			log.Printf("[context] HarnessConfig unparseable for %s: %v", sess.SessionID, err)
			return
		}
	}
	if cfg == nil {
		cfg = make(map[string]json.RawMessage)
	}
	key := harnessConfigKeyForInjectedPrompt(res.Delivery)
	if _, ok := cfg["system_prompt"]; ok {
		return
	}
	if _, ok := cfg[key]; ok {
		return
	}

	encoded, err := json.Marshal(content)
	if err != nil {
		log.Printf("[context] encode %s for %s: %v", key, sess.SessionID, err)
		return
	}
	cfg[key] = encoded

	merged, err := json.Marshal(cfg)
	if err != nil {
		log.Printf("[context] re-marshal HarnessConfig for %s: %v", sess.SessionID, err)
		return
	}
	sess.HarnessConfig = merged
	s.rememberPersona(sess, persona)
}

// placementNoteOfSession is what the session's placement tells its agent, or
// "" when it tells nothing. A placement that cannot be read is logged and the
// session starts without the note, as without its host prompt above.
func (s *Service) placementNoteOfSession(sessionID string) string {
	placement, recorded, err := s.Store.SessionPlacementOf(sessionID)
	if err != nil {
		log.Printf("[context] ERROR session %s starts WITHOUT its placement note: %v", sessionID, err)
		return ""
	}
	if !recorded {
		return ""
	}
	return placement.NoteForAgent
}

// withPlacementNote puts the placement note after the host prompt, under a
// heading of its own.
func withPlacementNote(prompt, note string) string {
	if note == "" {
		return prompt
	}
	section := "# Where this session runs\n\n" + note
	if prompt == "" {
		return section
	}
	return prompt + "\n\n" + section
}

// harnessConfigKeyForInjectedPrompt is the HarnessConfig key the injected text
// goes in for a delivery: see InjectPromptContext.
func harnessConfigKeyForInjectedPrompt(delivery string) string {
	if delivery == agents.PromptDeliveryNativeFile {
		return "append_system_prompt"
	}
	return "system_prompt"
}

// sessionContextTags reads the tags of the session's card from kanban-store,
// or nil for a session with no card. It reads them at every spawn rather than
// keeping a copy, so a tag added to the card reaches the next conversation.
func (s *Service) sessionContextTags(ctx context.Context, sess *store.Session) ([]string, error) {
	if sess.CardID == "" {
		return nil, nil
	}
	if s.IssueReads() == nil {
		return nil, fmt.Errorf("session names card %s but this server has no kanban-store to read its tags from (kanban-store is off)", sess.CardID)
	}
	tags, err := s.IssueReads().CardTags(ctx, sess.CardID)
	if err != nil {
		return nil, fmt.Errorf("read the tags of card %s: %w", sess.CardID, err)
	}
	return tags, nil
}

// describeMatchedContextSections names the context sections a resolution
// injected, by id and title, for a log line.
func describeMatchedContextSections(res *agents.ResolvedContext) string {
	var matched []string
	for _, entry := range res.Manifest {
		for _, section := range entry.MatchedSections {
			matched = append(matched, fmt.Sprintf("%d %q", section.SectionID, section.Title))
		}
	}
	if len(matched) == 0 {
		return "none"
	}
	return strings.Join(matched, ", ")
}

// Include the verified speaker's instructions after the host's own prompt
// on both harnesses. Refuse the spawn if the account guidance is missing.
func appendAccountInstructions(session *store.Session) error {
	if session.Purpose != store.AccountAgentPurpose {
		return nil
	}
	var config map[string]json.RawMessage
	if err := json.Unmarshal(session.HarnessConfig, &config); err != nil {
		return err
	}
	var instructions string
	if err := json.Unmarshal(config["account_instructions"], &instructions); err != nil {
		return err
	}
	if instructions == "" {
		return fmt.Errorf("empty account instructions")
	}
	if err := addToInjectedPrompt(config, session.Harness, instructions); err != nil {
		return err
	}
	delete(config, "account_instructions")
	merged, err := json.Marshal(config)
	if err != nil {
		return err
	}
	session.HarnessConfig = merged
	return nil
}

// addToInjectedPrompt puts text after whatever prompt the bridge gives the
// harness: Claude Code has a prompt of its own and takes an addition to it,
// every other harness takes the whole of it from the bridge.
func addToInjectedPrompt(config map[string]json.RawMessage, sessionHarness msg.Harness, text string) error {
	key := "system_prompt"
	if sessionHarness == msg.HarnessClaudeCode {
		key = "append_system_prompt"
	}
	var prompt string
	if raw, set := config[key]; set {
		if err := json.Unmarshal(raw, &prompt); err != nil {
			return fmt.Errorf("harness_config.%s is not a string: %w", key, err)
		}
	}
	if prompt != "" {
		prompt += "\n\n"
	}
	encoded, err := json.Marshal(prompt + text)
	if err != nil {
		return err
	}
	config[key] = encoded
	return nil
}
