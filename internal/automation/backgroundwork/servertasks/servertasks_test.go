package servertasks

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/inprocesshttp"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

func testSettings(t *testing.T, environment map[string]string) *servicesettings.Registry {
	t.Helper()
	settings, err := config.NewSettingsRegistry(servicesettings.MapEnvironment(environment))
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

func noServer(time.Duration) (string, *http.Client) {
	panic("this test calls no route")
}

// TestTheRegistryNamesOnlyDeclaredSettings builds the registry the server
// runs on: every task key, setting and switch must pass the registry's own
// checks and CheckSettings against the declared settings.
func TestTheRegistryNamesOnlyDeclaredSettings(t *testing.T) {
	registry, err := NewRegistry(Dependencies{Settings: testSettings(t, nil), HTTPClientToThisServer: noServer})
	if err != nil {
		t.Fatalf("NewRegistry = %v", err)
	}
	definitions := map[string]servicesettings.Definition{}
	for _, definition := range config.SettingDefinitions() {
		definitions[definition.Key] = definition
	}
	for _, task := range registry.Tasks() {
		if task.Kind != backgroundwork.KindContinuous || task.EnabledSettingKey == "" {
			continue
		}
		valueType := definitions[task.EnabledSettingKey].ValueType
		if valueType != msg.ServiceSettingValueTypeBoolean && valueType != msg.ServiceSettingValueTypeModelRole {
			t.Errorf("task %s is switched by %s, a %s setting", task.Key, task.EnabledSettingKey, valueType)
		}
		if !definitions[task.EnabledSettingKey].Editable {
			t.Errorf("task %s is switched by %s, which is not editable, so the page could not switch it", task.Key, task.EnabledSettingKey)
		}
	}
	for _, key := range []string{"session_archive", "prompt_file_scan", "conversation_archive", "postgres_dump", "postgres_restore_check", "session_review"} {
		task, found := registry.Task(key)
		if !found || task.Kind != backgroundwork.KindScheduled {
			t.Errorf("registry has no scheduled task %s", key)
		}
	}
	if task, _ := registry.Task("external_session_watcher"); task.SwitchedBy != backgroundwork.SwitchedByNothing {
		t.Errorf("external_session_watcher switched_by = %q, want always", task.SwitchedBy)
	}
}

func TestCheckSettingsRefusesAnUndeclaredOrMistypedSetting(t *testing.T) {
	definitions := []servicesettings.Definition{
		{Key: "a.enabled", ValueType: msg.ServiceSettingValueTypeBoolean},
		{Key: "a.model_role", ValueType: msg.ServiceSettingValueTypeModelRole},
		{Key: "a.interval", ValueType: msg.ServiceSettingValueTypeDuration},
	}
	continuous := func(switchedBy backgroundwork.SwitchedBy, enabledKey string, keys ...string) backgroundwork.Task {
		return backgroundwork.Task{Key: "a", Title: "A", Description: "A.", Group: backgroundwork.GroupUpkeep, Kind: backgroundwork.KindContinuous,
			SwitchedBy: switchedBy, EnabledSettingKey: enabledKey, SettingKeys: keys}
	}
	for _, test := range []struct {
		name    string
		task    backgroundwork.Task
		refused string
	}{
		{"fine", continuous(backgroundwork.SwitchedBySetting, "a.enabled", "a.enabled", "a.interval"), ""},
		{"undeclared setting", continuous(backgroundwork.SwitchedByNothing, "", "a.missing"), "does not declare"},
		{"switch not listed", continuous(backgroundwork.SwitchedBySetting, "a.enabled", "a.interval"), "does not list it"},
		{"switch not boolean", continuous(backgroundwork.SwitchedBySetting, "a.interval", "a.interval"), "not boolean"},
		{"role not a role", continuous(backgroundwork.SwitchedByModelRole, "a.enabled", "a.enabled"), "not model_role"},
	} {
		registry, err := backgroundwork.NewRegistry(test.task)
		if err != nil {
			t.Fatalf("%s: NewRegistry = %v", test.name, err)
		}
		err = registry.CheckSettings(definitions)
		if test.refused == "" && err != nil {
			t.Errorf("%s: CheckSettings = %v, want nil", test.name, err)
		}
		if test.refused != "" && (err == nil || !strings.Contains(err.Error(), test.refused)) {
			t.Errorf("%s: CheckSettings = %v, want an error containing %q", test.name, err, test.refused)
		}
	}
}

func TestDumpTasksAreOnByDefaultOnlyWithADumpsDirectory(t *testing.T) {
	for _, directory := range []string{"", "/var/backups/dumps"} {
		registry, err := NewRegistry(Dependencies{Settings: testSettings(t, map[string]string{"LLMBRIDGE_DATABASE_DUMPS_DIRECTORY": directory}),
			HTTPClientToThisServer: noServer})
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"postgres_dump", "postgres_restore_check"} {
			task, _ := registry.Task(key)
			if task.DefaultEnabled != (directory != "") {
				t.Errorf("dumps directory %q: %s default enabled = %t", directory, key, task.DefaultEnabled)
			}
			if problem := task.Problem(); (problem != "") != (directory == "") {
				t.Errorf("dumps directory %q: %s problem = %q", directory, key, problem)
			}
			if directory == "" {
				if _, err := task.Run(context.Background()); err == nil || !strings.Contains(err.Error(), config.SettingPostgresDumpsDirectory) {
					t.Errorf("%s with no dumps directory = %v, want an error naming %s", key, err, config.SettingPostgresDumpsDirectory)
				}
			}
		}
	}
}

func TestRecognizedCommandsKeepTheDumpAndItsCheckApart(t *testing.T) {
	registry, err := NewRegistry(Dependencies{Settings: testSettings(t, nil), HTTPClientToThisServer: noServer})
	if err != nil {
		t.Fatal(err)
	}
	dump, _ := registry.Task("postgres_dump")
	check, _ := registry.Task("postgres_restore_check")
	for _, test := range []struct {
		command     string
		dump, check bool
	}{
		{"/usr/local/bin/llm-bridge postgres-dump", true, false},
		{"/usr/local/bin/llm-bridge postgres-restore-check -exclude-schemas session_log", false, true},
		{"curl -sfS -X POST http://localhost:8160/files/scan", false, false},
	} {
		if got := dump.RecognizesCommand(test.command); got != test.dump {
			t.Errorf("postgres_dump recognizes %q = %t", test.command, got)
		}
		if got := check.RecognizesCommand(test.command); got != test.check {
			t.Errorf("postgres_restore_check recognizes %q = %t", test.command, got)
		}
	}
}

// requestRecorder answers every call with status and remembers what came in.
type requestRecorder struct {
	status int
	method string
	path   string
	body   string
}

func (recorder *requestRecorder) client(time.Duration) (string, *http.Client) {
	return inprocesshttp.BaseURL, inprocesshttp.Client(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		recorder.method, recorder.path, recorder.body = r.Method, r.URL.Path, string(body)
		w.WriteHeader(recorder.status)
		io.WriteString(w, `{"answer":"body"}`)
	}))
}

func TestARouteTaskAnswersTheBodyAndFailsOnANon2xx(t *testing.T) {
	recorder := &requestRecorder{status: http.StatusOK}
	settings := testSettings(t, map[string]string{"LLMBRIDGE_SESSIONS_ARCHIVE_INACTIVE_DAYS": "5"})
	registry, err := NewRegistry(Dependencies{Settings: settings, HTTPClientToThisServer: recorder.client})
	if err != nil {
		t.Fatal(err)
	}
	archive, _ := registry.Task("session_archive")
	output, err := archive.Run(context.Background())
	if err != nil || output != `{"answer":"body"}` {
		t.Fatalf("session_archive = %q, %v", output, err)
	}
	if recorder.method != http.MethodPost || recorder.path != "/admin/archive-old" || recorder.body != `{"inactive_days":5}` {
		t.Errorf("session_archive called %s %s %s", recorder.method, recorder.path, recorder.body)
	}
	recorder.status = http.StatusConflict
	scan, _ := registry.Task("prompt_file_scan")
	if _, err := scan.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "409") || !strings.Contains(err.Error(), `{"answer":"body"}`) {
		t.Errorf("prompt_file_scan on a 409 = %v, want an error with the status and the body", err)
	}
}

// Every task's Problem reads its settings with the getter of their declared
// type, so asking each, with every switch on and with every switch at its
// default, panics on none.
func TestEveryProblemReadsItsSettingsByTheirTypes(t *testing.T) {
	allOn := map[string]string{}
	for _, definition := range config.SettingDefinitions() {
		if definition.ValueType == msg.ServiceSettingValueTypeBoolean && definition.EnvironmentVariable != "" {
			allOn[definition.EnvironmentVariable] = "true"
		}
	}
	for _, environment := range []map[string]string{nil, allOn} {
		registry, err := NewRegistry(Dependencies{Settings: testSettings(t, environment), HTTPClientToThisServer: noServer, SpendRefreshProblem: "no admin key"})
		if err != nil {
			t.Fatal(err)
		}
		for _, task := range registry.Tasks() {
			if task.Problem != nil {
				task.Problem()
			}
		}
	}
}
