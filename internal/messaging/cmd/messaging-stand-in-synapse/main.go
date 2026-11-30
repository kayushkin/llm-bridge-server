// Command messaging-stand-in-synapse serves a stand-in for Synapse's client
// API with made-up rooms (internal/messaging/standinsynapse), for checking
// and measuring multichat where no real homeserver or chat account may be
// used: a test instance, or a benchmark.
//
//	messaging-stand-in-synapse -listen 127.0.0.1:18008 -rooms 380 -messages 20 -latency 70ms
package main

import (
	"flag"
	"log"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/messaging/standinsynapse"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:18008", "where to listen; keep it on loopback")
	serverName := flag.String("server-name", "chat.example.org", "the made-up homeserver's name")
	rooms := flag.Int("rooms", 380, "how many made-up rooms")
	messages := flag.Int("messages", 20, "made-up messages in each room")
	latency := flag.Duration("latency", 0, "how long each answer waits first")
	flag.Parse()
	server := standinsynapse.New(*serverName, *rooms, *messages, *latency)
	log.Printf("stand-in Synapse for %s on %s: %d rooms, %d messages each, %s per answer", *serverName, *listen, *rooms, *messages, *latency)
	log.Fatal(http.ListenAndServe(*listen, server))
}
