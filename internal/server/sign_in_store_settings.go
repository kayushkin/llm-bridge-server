package server

import (
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge/msg"
)

// signInStoreServiceName is the service GET /sign-in/settings describes, as
// standalone sign-in-store named itself.
const signInStoreServiceName = "sign-in-store"

// signInStoreSettingKeyByThisServerKey names each sign-in setting this server
// holds by the key standalone sign-in-store's GET /settings gave it. Sites
// that check sign-in (argraphments, agent-party) read sign_in_page_url and
// cookie_domain from that answer to send a signed-out visitor to the sign-in
// page. The standalone settings that named other stores, its own address,
// folder and tokens have no counterpart here, since sign-in runs in this
// process, so they are left out rather than described with values they no
// longer have.
var signInStoreSettingKeyByThisServerKey = map[string]string{
	"sign_in.page_url":                            "sign_in_page_url",
	"sign_in.cookie_domain":                       "cookie_domain",
	"sign_in.multichat_credential_id":             "multichat_credential_id",
	"sign_in.discord_application_id":              "discord_application_id",
	"sign_in.discord_client_secret_credential_id": "discord_client_secret_credential_id",
	"sign_in.discord_redirect_url":                "discord_redirect_url",
}

// handleSignInStoreSettings serves GET /sign-in/settings: sign-in's settings
// as standalone sign-in-store's GET /settings described them, under its keys,
// with the values in force here. It answers whether or not sign-in is on, as
// the standalone store did; an empty page address is how a caller learns it
// is off. Nothing here is a secret: the page address and cookie domain are
// what every signed-out page shows, and the rest are ids.
func (s *Server) handleSignInStoreSettings(w http.ResponseWriter, r *http.Request) {
	described := s.settings.Describe()
	answer := msg.ServiceSettings{Service: signInStoreServiceName, Settings: []msg.ServiceSetting{}, Kinds: described.Kinds, Sources: described.Sources}
	for _, setting := range described.Settings {
		signInStoreKey, held := signInStoreSettingKeyByThisServerKey[setting.Key]
		if !held {
			continue
		}
		setting.Key = signInStoreKey
		answer.Settings = append(answer.Settings, setting)
	}
	httpjson.WriteJSON(w, answer)
}
