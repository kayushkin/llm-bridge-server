// Command gmessages-web-bridge bridges Google Messages for web, read by a
// Chrome extension on the operator's Mac, into Matrix as an appservice.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	bridge "github.com/kayushkin/llm-bridge-server/internal/messaging/googlemessagesweb"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

func main() {
	settings, err := bridge.NewSettingsRegistry(servicesettings.ProcessEnvironment())
	if err != nil {
		log.Fatalf("read settings: %v", err)
	}
	extensionFiles := bridge.ExtensionFiles()
	version, err := bridge.ExtensionVersion(extensionFiles)
	if err != nil {
		log.Fatalf("embedded extension: %v", err)
	}

	store, err := bridge.OpenStore(settings.String(bridge.SettingDataDirectory))
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer store.Close()

	operatorUserID := settings.String(bridge.SettingOperatorMatrixUserID)
	matrix := bridge.NewMatrixClient(settings.String(bridge.SettingHomeserverURL), settings.String(bridge.SettingHomeserverDomain), settings.String(bridge.SettingAppserviceToken))
	core := bridge.NewBridge(store, matrix, operatorUserID)

	extensionMux := http.NewServeMux()
	(&bridge.ExtensionAPI{Bridge: core, Store: store, Token: settings.String(bridge.SettingExtensionToken), PublicBaseURL: settings.String(bridge.SettingPublicBaseURL), ExtensionFiles: extensionFiles}).Register(extensionMux)
	bridge.RegisterSettingsHandler(extensionMux, settings)

	appserviceMux := http.NewServeMux()
	(&bridge.AppserviceAPI{Bridge: core, Store: store, HomeserverToken: settings.String(bridge.SettingHomeserverToken), OperatorUserID: operatorUserID}).Register(appserviceMux)

	servers := []*http.Server{
		{Addr: settings.String(bridge.SettingExtensionListenAddress), Handler: extensionMux, ReadHeaderTimeout: 10 * time.Second},
		{Addr: settings.String(bridge.SettingAppserviceListenAddress), Handler: appserviceMux, ReadHeaderTimeout: 10 * time.Second},
	}
	failed := make(chan error, len(servers))
	for _, server := range servers {
		go func(server *http.Server) {
			log.Printf("listening on %s", server.Addr)
			if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		}(server)
	}
	log.Printf("gmessages-web-bridge up: extension version %s, operator %s", version, operatorUserID)
	// Rooms made before m.bridge marked one-to-one conversations get the mark.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		written, err := core.WriteBridgeStates(ctx)
		if err != nil {
			log.Fatalf("write m.bridge state of existing rooms: %v", err)
		}
		log.Printf("wrote m.bridge state of %d rooms", written)
	}()

	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	for {
		select {
		case err := <-failed:
			log.Fatalf("listen: %v", err)
		case <-ticker.C:
			if err := core.ReportStaleClaims(context.Background()); err != nil {
				log.Printf("report stale outbox claims: %v", err)
			}
		case <-stop:
			log.Println("shutting down")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			for _, server := range servers {
				_ = server.Shutdown(ctx)
			}
			cancel()
			return
		}
	}
}
