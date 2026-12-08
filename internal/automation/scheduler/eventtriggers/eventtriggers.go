// Package eventtriggers decides which incoming messages start a scheduler job,
// and which a session's subscription (internal/sessionsubscriptions) sends it.
//
// A job runs either on a cron schedule or on an event trigger: a kind of
// incoming message (internal/incomingmessages) and a list of conditions on the
// fields of a message of that kind. Each message that meets every condition
// starts one run, and the job's prompt is a text/template filled from that
// message. A subscription holds a trigger too, and each message that meets it
// is sent to the session that made it.
//
// The package knows each kind's Go type, the one the sender's message decodes
// into, so a trigger is checked when it is saved: a field the message does not
// have, a value of the wrong type, a regex that does not compile, or a prompt
// naming a missing field is refused then, rather than failing when the first
// message arrives.
//
// Until 2026-11-29 a trigger named a NATS subject ("subject":
// "messaging.inbound"); migration 0002 of the scheduler module rewrote every
// stored one to the kind ("message_kind": "chat_message_received").
package eventtriggers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/template"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
)

// Trigger is the event a job waits for.
type Trigger struct {
	// MessageKind is the kind of incoming message; it must be one of
	// MessageKinds.
	MessageKind string `json:"message_kind"`
	// Conditions must all hold for a message to start a run. None means every
	// message of the kind starts one.
	Conditions []Condition `json:"conditions"`
}

// Condition tests one field of the message, named by its JSON name. Exactly
// one of Equals and Regex is set.
type Condition struct {
	Field string `json:"field"`
	// Equals is a JSON value of the field's type: "discord", true, 3.
	Equals json.RawMessage `json:"equals,omitempty"`
	// Regex is an RE2 pattern the field must match; only for string fields.
	Regex string `json:"regex,omitempty"`
}

// MessageKind is a kind of incoming message a trigger may wait on, with the
// type its messages decode into.
type MessageKind struct {
	Name        string
	Description string
	// MessageType is the Go type a message of the kind decodes into.
	MessageType reflect.Type
	// IdempotencyField is the JSON name of the field that identifies one
	// message, the sender's id for it. A run is recorded against (job, this
	// field's value), so a message read twice starts nothing the second time.
	IdempotencyField string
}

// MessageKinds lists every kind a trigger may name: every kind of incoming
// message this server takes.
var MessageKinds = func() []MessageKind {
	kinds := make([]MessageKind, 0, len(incomingmessages.Kinds))
	for _, kind := range incomingmessages.Kinds {
		kinds = append(kinds, MessageKind{Name: kind.Name, Description: kind.Description, MessageType: kind.MessageType, IdempotencyField: kind.SourceMessageIDField})
	}
	return kinds
}()

// FindMessageKind returns the kind with this name.
func FindMessageKind(name string) (MessageKind, bool) {
	for _, kind := range MessageKinds {
		if kind.Name == name {
			return kind, true
		}
	}
	return MessageKind{}, false
}

// MessageKindNames lists the accepted kind names, sorted.
func MessageKindNames() []string {
	names := make([]string, 0, len(MessageKinds))
	for _, kind := range MessageKinds {
		names = append(names, kind.Name)
	}
	sort.Strings(names)
	return names
}

// Field is one field of a kind's message, as a trigger or a prompt names it.
type Field struct {
	Name string `json:"name"`
	// Type is "string", "boolean", "number" or "time".
	Type string `json:"type"`
	// goType and index locate the field on the Go struct.
	goType reflect.Type
	index  []int
}

var timeType = reflect.TypeOf(time.Time{})

// Fields lists the message's fields by JSON name, in declaration order.
func (kind MessageKind) Fields() []Field {
	var fields []Field
	for i := 0; i < kind.MessageType.NumField(); i++ {
		structField := kind.MessageType.Field(i)
		name := strings.Split(structField.Tag.Get("json"), ",")[0]
		if name == "" || name == "-" || !structField.IsExported() {
			continue
		}
		fields = append(fields, Field{Name: name, Type: fieldTypeName(structField.Type), goType: structField.Type, index: structField.Index})
	}
	return fields
}

func fieldTypeName(goType reflect.Type) string {
	if goType == timeType {
		return "time"
	}
	switch goType.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "number"
	default:
		return goType.String()
	}
}

func (kind MessageKind) field(name string) (Field, bool) {
	for _, field := range kind.Fields() {
		if field.Name == name {
			return field, true
		}
	}
	return Field{}, false
}

// Validate reports why the trigger and the prompt it fills cannot run, or ""
// if they can.
func Validate(trigger Trigger, prompt string) string {
	if problem := CheckTrigger(trigger); problem != "" {
		return "event_trigger." + problem
	}
	kind, _ := FindMessageKind(trigger.MessageKind)
	if _, err := RenderPrompt(prompt, Message{kind: kind, value: reflect.New(kind.MessageType).Elem()}); err != nil {
		return fmt.Sprintf("prompt: %s", err)
	}
	return ""
}

// CheckTrigger reports why the trigger cannot be held, or "" if it can. The
// problem names the trigger's own fields: message_kind, conditions[0].
func CheckTrigger(trigger Trigger) string {
	kind, known := FindMessageKind(trigger.MessageKind)
	if !known {
		return fmt.Sprintf("message_kind must be one of %s", strings.Join(MessageKindNames(), ", "))
	}
	for i, condition := range trigger.Conditions {
		if problem := validateCondition(kind, condition); problem != "" {
			return fmt.Sprintf("conditions[%d]: %s", i, problem)
		}
	}
	if kind.Name == incomingmessages.SchedulerRunFinishedKind && !namesOneJob(trigger.Conditions) {
		return `conditions must hold {"field":"job_id","equals":<a job's id>}: a trigger on scheduler_run_finished follows the runs of one job it names, since two jobs that each followed every run would start each other for ever`
	}
	return ""
}

// FollowsJob reports whether the trigger waits for runs of the job to finish:
// it is on scheduler_run_finished and a condition holds job_id equal to it.
func FollowsJob(trigger Trigger, jobID int64) bool {
	return slices.Contains(FollowedJobs(trigger), jobID)
}

// FollowedJobs lists the jobs whose runs a trigger on scheduler_run_finished
// follows: the ids its job_id conditions name. Any other trigger follows none.
func FollowedJobs(trigger Trigger) []int64 {
	if trigger.MessageKind != incomingmessages.SchedulerRunFinishedKind {
		return nil
	}
	var followed []int64
	for _, condition := range trigger.Conditions {
		var named int64
		if condition.Field == "job_id" && json.Unmarshal(condition.Equals, &named) == nil {
			followed = append(followed, named)
		}
	}
	return followed
}

// namesOneJob reports whether the conditions hold a scheduler_run_finished
// message to one job.
func namesOneJob(conditions []Condition) bool {
	for _, condition := range conditions {
		if condition.Field == "job_id" && len(condition.Equals) > 0 {
			return true
		}
	}
	return false
}

func validateCondition(kind MessageKind, condition Condition) string {
	field, known := kind.field(condition.Field)
	if !known {
		names := []string{}
		for _, f := range kind.Fields() {
			names = append(names, f.Name)
		}
		return fmt.Sprintf("field %q is not on %s messages; they have %s", condition.Field, kind.Name, strings.Join(names, ", "))
	}
	hasEquals, hasRegex := len(condition.Equals) > 0, condition.Regex != ""
	if hasEquals == hasRegex {
		return "set exactly one of equals and regex"
	}
	if hasRegex {
		if field.goType.Kind() != reflect.String {
			return fmt.Sprintf("regex works only on string fields; %s is a %s", field.Name, field.Type)
		}
		if _, err := regexp.Compile(condition.Regex); err != nil {
			return fmt.Sprintf("regex: %s", err)
		}
		return ""
	}
	if _, err := decodeEquals(field, condition.Equals); err != nil {
		return fmt.Sprintf("equals is not a %s: %s", field.Type, err)
	}
	return ""
}

func decodeEquals(field Field, equals json.RawMessage) (reflect.Value, error) {
	target := reflect.New(field.goType)
	decoder := json.NewDecoder(bytes.NewReader(equals))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target.Interface()); err != nil {
		return reflect.Value{}, err
	}
	return target.Elem(), nil
}

// Message is one decoded message of a kind.
type Message struct {
	kind  MessageKind
	value reflect.Value
}

// DecodeMessage decodes a message of a kind.
func DecodeMessage(kind MessageKind, data []byte) (Message, error) {
	target := reflect.New(kind.MessageType)
	if err := json.Unmarshal(data, target.Interface()); err != nil {
		return Message{}, fmt.Errorf("decode %s message: %w", kind.Name, err)
	}
	return Message{kind: kind, value: target.Elem()}, nil
}

// Value is the message as its kind's Go type: an
// incomingmessages.ChatMessageReceived, SessionStoppedWorking or
// SchedulerRunFinished.
func (m Message) Value() any {
	return m.value.Interface()
}

// IdempotencyKey is the value of the kind's IdempotencyField.
func (m Message) IdempotencyKey() string {
	field, _ := m.kind.field(m.kind.IdempotencyField)
	return fmt.Sprint(m.value.FieldByIndex(field.index).Interface())
}

// fieldValues maps every field's JSON name to its value. A field the message
// left out holds its zero value, so a template naming it renders "" rather than
// failing on a key an omitempty tag dropped.
func (m Message) fieldValues() map[string]any {
	values := map[string]any{}
	for _, field := range m.kind.Fields() {
		values[field.Name] = m.value.FieldByIndex(field.index).Interface()
	}
	return values
}

// Matches reports whether the message meets every condition of the trigger.
// The trigger must have passed Validate; an error means it did not.
func Matches(trigger Trigger, message Message) (bool, error) {
	for _, condition := range trigger.Conditions {
		field, known := message.kind.field(condition.Field)
		if !known {
			return false, fmt.Errorf("field %q is not on %s messages", condition.Field, message.kind.Name)
		}
		actual := message.value.FieldByIndex(field.index)
		if condition.Regex != "" {
			pattern, err := regexp.Compile(condition.Regex)
			if err != nil {
				return false, err
			}
			if !pattern.MatchString(actual.String()) {
				return false, nil
			}
			continue
		}
		wanted, err := decodeEquals(field, condition.Equals)
		if err != nil {
			return false, err
		}
		if !reflect.DeepEqual(actual.Interface(), wanted.Interface()) {
			return false, nil
		}
	}
	return true, nil
}

// RenderPrompt fills the prompt template from the message. Fields are named
// by their JSON names: {{.body}}, {{.sender_display_name}}. A name the message
// does not have is an error, not an empty string.
func RenderPrompt(prompt string, message Message) (string, error) {
	tmpl, err := template.New("prompt").Option("missingkey=error").Parse(prompt)
	if err != nil {
		return "", err
	}
	var rendered strings.Builder
	if err := tmpl.Execute(&rendered, message.fieldValues()); err != nil {
		return "", err
	}
	return rendered.String(), nil
}
