package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/messaging/db"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/discordbridge"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/shortnamer"
)

// shortNamerMaxTokens caps one model reply: 40 names of a path and a few
// words each come to about 3,000 tokens.
const ShortNamerMaxTokens = 12000

// assignShortNamesHandler serves POST /short-names/assign[?dry_run=true]: it
// names every conversation with no current name in short-name-store's
// namespace messages, and answers what it named, refused and skipped. A dry
// run writes nothing. A second call while one runs is a 409.
func (r *Router) assignShortNamesHandler(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		r.writeError(w, 405, "Method not allowed")
		return
	}
	dryRun := false
	switch req.URL.Query().Get("dry_run") {
	case "", "false":
	case "true":
		dryRun = true
	default:
		r.writeError(w, 400, "dry_run must be true or false")
		return
	}
	var missing []string
	if r.matrix == nil {
		missing = append(missing, "messaging.synapse_url and messaging.matrix_token")
	}
	if r.shortNameAssigner.Store == nil {
		missing = append(missing, "the short names module")
	}
	if r.discordDBPath == "" {
		missing = append(missing, "messaging.discord_bridge_database_path")
	}
	if r.people == nil {
		missing = append(missing, "the people records")
	}
	if r.shortNameAssigner.Model == nil {
		missing = append(missing, "the one-shot model router")
	}
	if len(missing) > 0 {
		r.writeError(w, 503, "short names need "+strings.Join(missing, ", ")+", which this server does not have")
		return
	}

	inputs, err := r.shortNameInputs()
	if err != nil {
		r.writeError(w, 500, err.Error())
		return
	}
	result, err := r.shortNameAssigner.Run(req.Context(), inputs, dryRun)
	if errors.Is(err, shortnamer.ErrRunInProgress) {
		r.writeError(w, 409, err.Error())
		return
	}
	if err != nil {
		// What the run did before it stopped is part of the answer: names
		// written before the failure are in short-name-store for good.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(502)
		r.writeJSON(w, map[string]any{"error": err.Error(), "result": result})
		return
	}
	r.writeJSON(w, result)
}

// shortNameInputs gathers the facts the pass names from: the conversations,
// their links, their message counts, the Discord bridge's server channels and
// people-store's names for linked accounts.
func (r *Router) shortNameInputs() (shortnamer.Inputs, error) {
	conversations, err := r.listConversations()
	if err != nil {
		return shortnamer.Inputs{}, err
	}
	links, err := db.ListConversationLinks(r.db)
	if err != nil {
		return shortnamer.Inputs{}, err
	}
	counts, err := db.MessageCountsByRoom(r.db)
	if err != nil {
		return shortnamer.Inputs{}, err
	}

	bridge, err := discordbridge.Open(r.discordDBPath)
	if err != nil {
		return shortnamer.Inputs{}, err
	}
	channelRooms, err := discordbridge.ServerChannelRooms(bridge)
	bridge.Close()
	if err != nil {
		return shortnamer.Inputs{}, err
	}
	discordChannelByRoomID := map[string]shortnamer.DiscordChannel{}
	for roomID, channel := range channelRooms {
		discordChannelByRoomID[roomID] = shortnamer.DiscordChannel{ServerID: channel.DiscordServerID,
			ServerName: channel.ServerName, ChannelName: channel.ChannelName, CategoryName: channel.CategoryName}
	}

	identities, err := r.people.MatrixUserIdentities()
	if err != nil {
		return shortnamer.Inputs{}, err
	}
	persons, err := r.people.Persons()
	if err != nil {
		return shortnamer.Inputs{}, err
	}
	personNameByUserID := map[string]string{}
	for userID, identity := range identities {
		if person, ok := persons[identity.PersonID]; ok && person.DeletedAt == 0 {
			personNameByUserID[userID] = person.DisplayName
		}
	}

	inputs := shortnamer.Inputs{
		Rooms:         shortnamer.RoomsFromConversations(conversations, personNameByUserID, discordChannelByRoomID),
		MessageCounts: counts,
	}
	// The pass skips a room with no logged messages before it looks at the
	// bridge's channel id, so only the rooms it may name cost a Synapse request.
	for i := range inputs.Rooms {
		if counts[inputs.Rooms[i].RoomID] == 0 {
			continue
		}
		channelID, err := r.matrix.BridgeChannelID(inputs.Rooms[i].RoomID)
		if err != nil {
			return shortnamer.Inputs{}, err
		}
		inputs.Rooms[i].BridgeChannelID = channelID
	}
	for _, link := range links {
		inputs.Links = append(inputs.Links, link.RoomIDs)
	}
	return inputs, nil
}
