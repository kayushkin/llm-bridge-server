// Package standinsynapse is a stand-in for Synapse's client API, holding
// made-up rooms in memory, for measuring and checking multichat without a
// real homeserver or any real chat account. It answers the calls multichat
// makes (whoami, joined rooms, room state, members, messages, sends,
// reactions and a long-polled /sync) and one of its own,
// POST /_stand_in/rooms/{room_id}/messages, which plays a person sending a
// message on a bridged platform. Every homeserver answer but a long-polled
// /sync waits Latency first, as a homeserver on the same host takes time to
// answer.
//
// It is test tooling: nothing in production calls it.
package standinsynapse

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Event is one timeline event of a room.
type Event struct {
	EventID        string         `json:"event_id"`
	Type           string         `json:"type"`
	Sender         string         `json:"sender"`
	OriginServerTS int64          `json:"origin_server_ts"`
	Content        map[string]any `json:"content"`
	RoomID         string         `json:"room_id,omitempty"`
	sequence       int64
}

// Room is one made-up room.
type Room struct {
	ID       string
	Name     string
	Platform string
	// Members are the room's members besides us and the bridge bot.
	Members []string
	events  []Event
}

// Server is the stand-in homeserver.
type Server struct {
	// ServerName ends every user and room id.
	ServerName string
	// Self is the account multichat acts as.
	Self string
	// Latency is how long each answer waits first.
	Latency time.Duration

	mu       sync.Mutex
	closed   bool
	changed  *sync.Cond
	rooms    map[string]*Room
	order    []string
	sequence int64
}

// New makes a stand-in with roomCount rooms on WhatsApp, each with one other
// person and messagesPerRoom messages from them, the newest an hour ago.
func New(serverName string, roomCount, messagesPerRoom int, latency time.Duration) *Server {
	server := &Server{ServerName: serverName, Self: "@admin:" + serverName, Latency: latency, rooms: map[string]*Room{}}
	server.changed = sync.NewCond(&server.mu)
	start := time.Now().Add(-time.Hour).Add(-time.Duration(roomCount*messagesPerRoom) * time.Second)
	for index := 0; index < roomCount; index++ {
		person := fmt.Sprintf("@whatsapp_1555000%04d:%s", index, serverName)
		room := &Room{ID: fmt.Sprintf("!room%04d:%s", index, serverName), Name: fmt.Sprintf("Made-up group %d", index), Platform: "whatsapp", Members: []string{person}}
		if index%2 == 0 {
			room.Name = ""
		}
		server.rooms[room.ID] = room
		server.order = append(server.order, room.ID)
		for message := 0; message < messagesPerRoom; message++ {
			start = start.Add(time.Second)
			server.appendLocked(room, person, "m.room.message", map[string]any{"msgtype": "m.text", "body": fmt.Sprintf("made-up message %d", message)}, start)
		}
	}
	return server
}

func (server *Server) appendLocked(room *Room, sender, eventType string, content map[string]any, at time.Time) Event {
	server.sequence++
	event := Event{EventID: fmt.Sprintf("$event%d", server.sequence), Type: eventType, Sender: sender, OriginServerTS: at.UnixMilli(), Content: content, sequence: server.sequence}
	room.events = append(room.events, event)
	server.changed.Broadcast()
	return event
}

// Close answers every waiting /sync at once, and every later one without
// waiting, so the HTTP server in front of it can close.
func (server *Server) Close() {
	server.mu.Lock()
	server.closed = true
	server.changed.Broadcast()
	server.mu.Unlock()
}

// RoomIDs are the rooms, in the order they were made.
func (server *Server) RoomIDs() []string {
	server.mu.Lock()
	defer server.mu.Unlock()
	return append([]string(nil), server.order...)
}

// Inject plays the room's person sending body now, and answers the event.
func (server *Server) Inject(roomID, body string) (Event, error) {
	server.mu.Lock()
	defer server.mu.Unlock()
	room, found := server.rooms[roomID]
	if !found {
		return Event{}, fmt.Errorf("no room %s", roomID)
	}
	return server.appendLocked(room, room.Members[0], "m.room.message", map[string]any{"msgtype": "m.text", "body": body}, time.Now()), nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func notFound(w http.ResponseWriter, what string) {
	writeJSON(w, http.StatusNotFound, map[string]string{"errcode": "M_NOT_FOUND", "error": what})
}

func (server *Server) bridgeBot(room *Room) string {
	return "@" + room.Platform + "bot:" + server.ServerName
}

// ServeHTTP answers one call. A long-polled /sync is not delayed, since a
// homeserver answers one as soon as an event arrives, and neither is the
// stand-in's own route, which is no homeserver's.
func (server *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.EscapedPath()
	longPoll := path == "/_matrix/client/v3/sync" && r.URL.Query().Get("timeout") != "" && r.URL.Query().Get("timeout") != "0"
	if !longPoll && !strings.HasPrefix(path, "/_stand_in/") {
		time.Sleep(server.Latency)
	}
	switch {
	case path == "/_matrix/client/v3/account/whoami":
		writeJSON(w, http.StatusOK, map[string]string{"user_id": server.Self})
	case path == "/_matrix/client/v3/joined_rooms":
		writeJSON(w, http.StatusOK, map[string]any{"joined_rooms": server.RoomIDs()})
	case path == "/_matrix/client/v3/sync":
		server.sync(w, r)
	case path == "/_synapse/admin/v2/users":
		server.mu.Lock()
		users := []map[string]any{{"name": server.Self, "displayname": "admin", "admin": true}}
		for _, roomID := range server.order {
			for _, member := range server.rooms[roomID].Members {
				users = append(users, map[string]any{"name": member, "displayname": strings.TrimPrefix(strings.Split(member, ":")[0], "@")})
			}
		}
		server.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"users": users, "next_token": nil, "total": len(users)})
	case strings.HasPrefix(path, "/_matrix/client/v3/profile/"):
		user, _ := url.PathUnescape(strings.TrimSuffix(strings.TrimPrefix(path, "/_matrix/client/v3/profile/"), "/displayname"))
		writeJSON(w, http.StatusOK, map[string]string{"displayname": strings.TrimPrefix(strings.Split(user, ":")[0], "@")})
	case strings.HasPrefix(path, "/_matrix/client/v3/rooms/"):
		server.room(w, r, strings.TrimPrefix(path, "/_matrix/client/v3/rooms/"))
	case strings.HasPrefix(path, "/_stand_in/rooms/") && r.Method == http.MethodPost:
		roomID, _ := url.PathUnescape(strings.TrimSuffix(strings.TrimPrefix(path, "/_stand_in/rooms/"), "/messages"))
		var body struct {
			Body string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		event, err := server.Inject(roomID, body.Body)
		if err != nil {
			notFound(w, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, event)
	default:
		notFound(w, "the stand-in does not answer "+r.Method+" "+path)
	}
}

func (server *Server) room(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.SplitN(rest, "/", 2)
	roomID, _ := url.PathUnescape(parts[0])
	action := ""
	if len(parts) == 2 {
		action = parts[1]
	}
	server.mu.Lock()
	room, found := server.rooms[roomID]
	server.mu.Unlock()
	if !found {
		notFound(w, "no room "+roomID)
		return
	}
	switch {
	case action == "state/m.room.name":
		if room.Name == "" {
			notFound(w, "no name")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"name": room.Name})
	case action == "state":
		writeJSON(w, http.StatusOK, server.stateEvents(room))
	case strings.HasPrefix(action, "members"):
		var chunk []map[string]any
		for _, member := range server.memberIDs(room) {
			chunk = append(chunk, map[string]any{"type": "m.room.member", "state_key": member, "content": map[string]string{"membership": "join", "displayname": strings.TrimPrefix(strings.Split(member, ":")[0], "@")}})
		}
		writeJSON(w, http.StatusOK, map[string]any{"chunk": chunk})
	case action == "messages":
		server.messages(w, r, room)
	case strings.HasPrefix(action, "send/"):
		eventType := strings.SplitN(strings.TrimPrefix(action, "send/"), "/", 2)[0]
		var content map[string]any
		if err := json.NewDecoder(r.Body).Decode(&content); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		server.mu.Lock()
		event := server.appendLocked(room, server.Self, eventType, content, time.Now())
		server.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]string{"event_id": event.EventID})
	case strings.HasPrefix(action, "join") || strings.HasPrefix(action, "invite"):
		writeJSON(w, http.StatusOK, map[string]string{"room_id": roomID})
	default:
		notFound(w, "the stand-in does not answer "+action)
	}
}

func (server *Server) memberIDs(room *Room) []string {
	return append([]string{server.Self, server.bridgeBot(room)}, room.Members...)
}

func (server *Server) stateEvents(room *Room) []map[string]any {
	events := []map[string]any{{"type": "m.bridge", "state_key": room.Platform, "content": map[string]any{
		"bridgebot": server.bridgeBot(room), "protocol": map[string]string{"id": room.Platform},
		"channel": map[string]string{"id": strings.TrimPrefix(strings.Split(room.ID, ":")[0], "!")}}}}
	if room.Name != "" {
		events = append(events, map[string]any{"type": "m.room.name", "state_key": "", "content": map[string]string{"name": room.Name}})
	}
	for _, member := range server.memberIDs(room) {
		events = append(events, map[string]any{"type": "m.room.member", "state_key": member, "content": map[string]string{"membership": "join"}})
	}
	return events
}

func (server *Server) messages(w http.ResponseWriter, r *http.Request, room *Room) {
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || limit <= 0 {
		limit = 10
	}
	before := int64(1 << 62)
	if from := r.URL.Query().Get("from"); from != "" {
		if parsed, err := strconv.ParseInt(strings.TrimPrefix(from, "t"), 10, 64); err == nil {
			before = parsed
		}
	}
	server.mu.Lock()
	var chunk []Event
	for index := len(room.events) - 1; index >= 0 && len(chunk) < limit; index-- {
		event := room.events[index]
		if event.sequence < before && event.Type == "m.room.message" {
			chunk = append(chunk, event)
		}
	}
	server.mu.Unlock()
	answer := map[string]any{"chunk": chunk, "start": "t0"}
	if len(chunk) == limit {
		answer["end"] = "t" + strconv.FormatInt(chunk[len(chunk)-1].sequence, 10)
	}
	writeJSON(w, http.StatusOK, answer)
}

// sync answers every event after since, waiting up to timeout for one.
func (server *Server) sync(w http.ResponseWriter, r *http.Request) {
	since := int64(-1)
	if value := r.URL.Query().Get("since"); value != "" {
		parsed, err := strconv.ParseInt(strings.TrimPrefix(value, "s"), 10, 64)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "since " + value})
			return
		}
		since = parsed
	}
	timeout, _ := strconv.Atoi(r.URL.Query().Get("timeout"))
	deadline := time.Now().Add(time.Duration(timeout) * time.Millisecond)
	server.mu.Lock()
	if since >= 0 && timeout > 0 {
		timer := time.AfterFunc(time.Until(deadline), func() {
			server.mu.Lock()
			server.changed.Broadcast()
			server.mu.Unlock()
		})
		for server.sequence <= since && time.Now().Before(deadline) && !server.closed {
			server.changed.Wait()
		}
		timer.Stop()
	}
	join := map[string]any{}
	if since >= 0 {
		for _, roomID := range server.order {
			var events []Event
			for _, event := range server.rooms[roomID].events {
				if event.sequence > since {
					events = append(events, event)
				}
			}
			if len(events) > 0 {
				join[roomID] = map[string]any{"timeline": map[string]any{"events": events, "limited": false, "prev_batch": "t" + strconv.FormatInt(since, 10)}, "state": map[string]any{"events": []any{}}}
			}
		}
	}
	next := "s" + strconv.FormatInt(server.sequence, 10)
	server.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"next_batch": next, "rooms": map[string]any{"join": join, "invite": map[string]any{}, "leave": map[string]any{}}})
}
