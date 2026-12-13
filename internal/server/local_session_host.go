package server

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
	"github.com/kayushkin/llm-bridge-server/internal/sessionhost"
	"github.com/kayushkin/llm-bridge/msg"
)

// StartLocalSessionHostListener serves only the local runner. Its identity
// comes from the kernel and its machine id from the existing local machine.
func (s *Server) StartLocalSessionHostListener(socket string) error {
	if socket == "" {
		return nil
	}
	machines, err := s.harnessStore.ListMachines()
	if err != nil {
		return err
	}
	var local *msg.Machine
	for index := range machines {
		if machines[index].Transport != msg.TransportLocal {
			continue
		}
		if local != nil {
			return errors.New("session host needs a single local machine")
		}
		local = &machines[index]
	}
	if local == nil {
		return errors.New("session host needs a local machine")
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return fmt.Errorf("listen for local session host: %w", err)
	}
	s.harness.Runners().SetLocalMachine(local.ID)
	server := http.Server{Handler: s.localSessionHostMux(local), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("[session-host] listener failed: %v", err)
		}
	}()
	return nil
}

// The session host has its own listener. Its route never registers on the
// gateway, even when the caller holds an administrator or service token.
func (s *Server) localSessionHostMux(local *msg.Machine) *httproutes.RecordingMux {
	upgrader := websocket.Upgrader{}
	mux := httproutes.NewRecordingMux()
	mux.HandleFunc("GET /runner", func(w http.ResponseWriter, r *http.Request) {
		connection, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			log.Printf("[session-host] upgrade: %v", err)
			return
		}
		defer connection.Close()
		if err := sessionhost.CheckPeer(connection.UnderlyingConn(), "llm-bridge-session-host.service"); err != nil {
			log.Printf("[session-host] refused: %v", err)
			return
		}
		if err := s.harness.Runners().AcceptRunner(r.Context(), connection, local, "llm-bridge-server"); err != nil {
			log.Printf("[session-host] connection closed: %v", err)
		}
	})
	return mux
}
