// Package absorbedstores names where each store that now runs inside
// llm-bridge-server answered when it ran on its own, so a test can hold the
// repo to never calling one of those addresses again. After the landing those
// ports answer nothing, or something else: every such store answers under the
// bridge's own address, at its prefix in the README route table, and only to
// a caller with a credential.
package absorbedstores

// StandalonePortsByStore is the loopback port each absorbed store listened on
// as a standalone service, read from its old unit and the old
// DefaultListenAddress constants. gmessages-web-bridge's appservice listener
// (8327) is not here: the bridge still opens it, for Synapse.
var StandalonePortsByStore = map[string]string{
	"scheduler":                          "8092",
	"model-store":                        "8155",
	"log-store":                          "8175",
	"usage-store":                        "8185",
	"noteboard":                          "8191",
	"mailstack":                          "8195",
	"agent-store":                        "8300",
	"skill-store":                        "8301",
	"tool-store":                         "8302",
	"permission-store":                   "8304",
	"kanban-store":                       "8305",
	"repo-store":                         "8306",
	"bundle-store":                       "8307",
	"orchestrator":                       "8310",
	"prediction-store":                   "8313",
	"principal-store":                    "8314",
	"grant-store":                        "8315",
	"file-store":                         "8317",
	"work-graph-store":                   "8319",
	"project-store":                      "8320",
	"people-store":                       "8321",
	"journal-store":                      "8322",
	"eval-store":                         "8323",
	"rule-store":                         "8324",
	"short-name-store":                   "8325",
	"gmessages-web-bridge extension API": "8326",
	"sign-in-store":                      "8328",
	"photo-store":                        "8329",
	"location-store":                     "8333",
	"activity-store":                     "8336",
	"message-store":                      "8337",
	"budget-store":                       "8340",
	"possession-store":                   "8341",
	"calendar-store":                     "8342",
	"reference-store":                    "8343",
	"time-ledger-store":                  "8344",
	"multichat":                          "8402",
}
