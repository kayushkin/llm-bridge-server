package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Sites that check sign-in read the sign-in page address and the cookie
// domain from sign-in-store's GET /settings, with no credential, at start.
// The bridge answers it under /sign-in/ in the same shape and keys.
func TestSignInSettingsAnswerAsStandaloneSignInStoreDid(t *testing.T) {
	test := newAccessTestServer(t)
	settings, err := config.NewSettingsRegistry(servicesettings.MapEnvironment(map[string]string{
		config.SignInPageURLEnvironmentVariable:      "https://sign-in.example.test/signin",
		config.SignInCookieDomainEnvironmentVariable: "example.test",
	}))
	if err != nil {
		t.Fatal(err)
	}
	test.server.settings = settings

	answer := test.call(t, callerWithNoCredential, http.MethodGet, "/sign-in/settings", "")
	if answer.Code != http.StatusOK {
		t.Fatalf("GET /sign-in/settings with no credential = %d %s, want 200", answer.Code, answer.Body)
	}
	var described msg.ServiceSettings
	if err := json.Unmarshal(answer.Body.Bytes(), &described); err != nil {
		t.Fatalf("not a settings list: %v", err)
	}
	values := map[string]string{}
	for _, setting := range described.Settings {
		values[setting.Key] = setting.Value
	}
	if described.Service != "sign-in-store" || values["sign_in_page_url"] != "https://sign-in.example.test/signin" || values["cookie_domain"] != "example.test" {
		t.Fatalf("answer %s; want sign-in-store's keys with this server's values", answer.Body)
	}
	if len(described.Settings) != len(signInStoreSettingKeyByThisServerKey) {
		t.Errorf("described %d settings, want the %d sign-in settings this server holds", len(described.Settings), len(signInStoreSettingKeyByThisServerKey))
	}
	for _, setting := range described.Settings {
		if setting.Kind == msg.ServiceSettingKindSecret {
			t.Errorf("the open answer describes a secret: %s", setting.Key)
		}
	}
}

// Every key the answer renames is a setting this server declares, so a
// renamed or retired sign_in. setting cannot drop out of the answer unseen.
func TestEverySignInStoreSettingKeyNamesASettingThisServerDeclares(t *testing.T) {
	settings, err := config.NewSettingsRegistry(servicesettings.MapEnvironment(nil))
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	for _, setting := range settings.Describe().Settings {
		declared[setting.Key] = true
	}
	for thisServerKey := range signInStoreSettingKeyByThisServerKey {
		if !declared[thisServerKey] {
			t.Errorf("%s is not a setting this server declares", thisServerKey)
		}
	}
}
