package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of the settings that say which character answers a person's chat
// (internal/sessions/session_persona.go).
const (
	SettingSessionsPersonaAgentSlug              = "sessions.persona.agent_slug"
	SettingSessionsPersonaNotesMaximumCharacters = "sessions.persona.notes_maximum_characters"
)

// sessionPersonaSettingDefinitions declares the settings above.
func sessionPersonaSettingDefinitions() []servicesettings.Definition {
	return []servicesettings.Definition{
		{Key: SettingSessionsPersonaAgentSlug, EnvironmentVariable: "LLMBRIDGE_SESSIONS_PERSONA_AGENT_SLUG", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeString, Editable: true,
			Description: "The agent-store slug of the character that answers every chat a person talks in. Such a chat starts with the context sections tagged persona:<slug> in its system prompt, and, when it runs as an administrator and no chat link lets others in, with the character's own notes: the one tagged <slug>-with-<principal id> about that person, and its memory, tagged <slug>-memory-for-operator and <slug>-memory-for-anyone. Anyone else's chat gets only the memory for anyone. A conversation that already started without the character keeps going without it. Scheduled jobs, delegates and every other session no person talks in get nothing. Empty, the default, gives no chat a character. Read when a conversation starts."},
		{Key: SettingSessionsPersonaNotesMaximumCharacters, EnvironmentVariable: "LLMBRIDGE_SESSIONS_PERSONA_NOTES_MAXIMUM_CHARACTERS", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeInteger, Editable: true, Default: "24000",
			Description: "The most characters of the character's notes one chat starts with. A note that does not fit is cut at a line, and the chat is told how much was left out and the note's id. 0 or less loads no notes. Read at each start."},
	}
}
