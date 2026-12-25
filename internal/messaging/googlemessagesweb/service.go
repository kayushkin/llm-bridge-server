package googlemessagesweb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"
)

// Listener is gmessages-web-bridge running in this server: the extension
// and operator APIs, which the server mounts on its own listener, and the
// appservice listener Synapse sends transactions to.
type Listener struct {
	extension  http.Handler
	operator   http.Handler
	appservice *http.Server
}

// Start runs the bridge on database, the google_messages_web module's pool:
// it listens for Synapse on config.AppserviceListenAddress, rewrites every
// room's m.bridge state once, and reports stale outbox claims every minute
// until ctx ends. The extension API is ExtensionHandler, for the server to
// mount.
func Start(ctx context.Context, database *sql.DB, config Config) (*Listener, error) {
	extensionFiles := ExtensionFiles()
	version, err := ExtensionVersion(extensionFiles)
	if err != nil {
		return nil, fmt.Errorf("google messages web: the embedded extension: %w", err)
	}
	store := NewStore(database)
	matrix := NewMatrixClient(config.HomeserverURL, config.HomeserverDomain, config.AppserviceToken)
	core := NewBridge(store, matrix, config.OperatorMatrixUserID)

	activity := newExtensionActivity()
	extensionMux := http.NewServeMux()
	(&ExtensionAPI{Bridge: core, Store: store, Token: config.ExtensionToken, PublicBaseURL: config.PublicBaseURL, ExtensionFiles: extensionFiles, activity: activity}).Register(extensionMux)
	operatorMux := http.NewServeMux()
	(&OperatorAPI{Bridge: core, activity: activity}).Register(operatorMux)
	appserviceMux := http.NewServeMux()
	(&AppserviceAPI{Bridge: core, Store: store, HomeserverToken: config.HomeserverToken, OperatorUserID: config.OperatorMatrixUserID}).Register(appserviceMux)

	// Listen before returning, so an address that cannot be taken stops the
	// server's start rather than a goroutine's.
	listener, err := net.Listen("tcp", config.AppserviceListenAddress)
	if err != nil {
		return nil, fmt.Errorf("google messages web: listen for Synapse on %s: %w", config.AppserviceListenAddress, err)
	}
	appservice := &http.Server{Handler: appserviceMux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := appservice.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("google messages web: the appservice listener on %s stopped: %v", config.AppserviceListenAddress, err)
		}
	}()
	log.Printf("google messages web: extension version %s, operator %s, appservice on %s", version, config.OperatorMatrixUserID, config.AppserviceListenAddress)

	// Rooms made before m.bridge marked one-to-one conversations get the mark.
	go func() {
		writing, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		written, err := core.WriteBridgeStates(writing)
		if err != nil {
			log.Printf("google messages web: ERROR: write m.bridge state of existing rooms: %v", err)
			return
		}
		log.Printf("google messages web: wrote m.bridge state of %d rooms", written)
	}()
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := core.ReportStaleClaims(ctx); err != nil {
					log.Printf("google messages web: ERROR: report stale outbox claims: %v", err)
				}
			}
		}
	}()
	return &Listener{extension: extensionMux, operator: operatorMux, appservice: appservice}, nil
}

// ExtensionHandler serves the Chrome extension's routes, rooted at /.
func (listener *Listener) ExtensionHandler() http.Handler { return listener.extension }

// OperatorHandler serves the operator's routes, rooted at /: which images are
// saved, approving one, and whether texts are arriving.
func (listener *Listener) OperatorHandler() http.Handler { return listener.operator }

// Close stops the appservice listener.
func (listener *Listener) Close() {
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := listener.appservice.Shutdown(shutdown); err != nil {
		log.Printf("google messages web: closing the appservice listener: %v", err)
	}
}
