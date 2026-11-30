package models

// LoginProvider defines the interface for an LLM auth provider.
type LoginProvider interface {
	ID() string
	Login(callbacks LoginCallbacks) (*AuthProfileCredential, error)
	RefreshToken(cred *AuthProfileCredential) (*AuthProfileCredential, error)
}

// LoginCallbacks provides hooks for interactive login flows.
type LoginCallbacks struct {
	OnAuthURL func(url string) error               // open browser
	OnPrompt  func(message string) (string, error) // get user input
}
