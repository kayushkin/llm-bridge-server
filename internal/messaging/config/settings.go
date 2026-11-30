// Package config is what multichat reads when it runs inside this server,
// and the settings of the commands that call it from a shell
// (commands.go). The server declares every setting in internal/config
// (messaging_settings.go) and hands the values in as a Config.
package config

// Config is multichat's configuration in this server.
type Config struct {
	// SynapseURL and MatrixToken reach Synapse's client API as the Matrix
	// account the bridges are logged in as.
	SynapseURL  string
	MatrixToken string

	// The mautrix bridges' SQLite files, read for what Matrix does not carry.
	TelegramBridgeDatabasePath       string
	TelegramSelfUserID               string
	MetaBridgeDatabasePath           string
	DiscordBridgeDatabasePath        string
	DiscordBridgeConfigPath          string
	WhatsAppBridgeDatabasePath       string
	GoogleMessagesBridgeDatabasePath string
	SignalBridgeDatabasePath         string

	// DiscordEmojiBotCredentialID, AuthStoreURL and AuthStoreToken let the
	// emoji refresh fetch the Discord bot token from auth-store; the bot
	// accounts fetch theirs the same way.
	DiscordEmojiBotCredentialID string
	AuthStoreURL                string
	AuthStoreToken              string

	// ShortNamerModelRole is the model-store role the short-name pass asks.
	ShortNamerModelRole string

	// DiscordSignupStoreURL is empty when the bot's reaction rules are not carried.
	DiscordSignupStoreURL string
}

// MatrixConfigured reports whether both halves of the Matrix client are set.
func (c Config) MatrixConfigured() bool {
	return c.SynapseURL != "" && c.MatrixToken != ""
}
