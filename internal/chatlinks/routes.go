package chatlinks

import "github.com/kayushkin/llm-bridge-server/internal/httproutes"

// Mount registers the chat link routes on the server's mux.
func (s *Service) Mount(mux httproutes.Mux) {
	mux.HandleFunc("GET /account-chats/{principal}", s.getAccountChat)
	mux.HandleFunc("POST /account-chats/{principal}/preview", s.previewAccountChat)
	mux.HandleFunc("PUT /account-chats/{principal}", s.putAccountChat)
	mux.HandleFunc("POST /account-chats/{principal}/administrator-questions", s.askAdministrator)
	mux.HandleFunc("POST /account-chat-replies/administrator-questions", s.askAdministratorFromReply)
	mux.HandleFunc("POST /sessions/{id}/chat-links", s.HandleCreateChatLink)
	mux.HandleFunc("GET /sessions/{id}/chat-links", s.HandleListChatLinks)
	mux.HandleFunc("GET /sessions/{id}/chat-links/{link_id}", s.HandleGetChatLink)
	mux.HandleFunc("POST /sessions/{id}/chat-links/{link_id}/end", s.HandleEndChatLink)
}
