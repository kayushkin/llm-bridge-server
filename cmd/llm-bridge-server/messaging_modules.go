package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/ownership"
	"github.com/kayushkin/llm-bridge-server/internal/inprocesshttp"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/api"
	messagingconfig "github.com/kayushkin/llm-bridge-server/internal/messaging/config"
	messagingdb "github.com/kayushkin/llm-bridge-server/internal/messaging/db"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/googlemessagesweb"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/people"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/service"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/shortnamer"
	"github.com/kayushkin/llm-bridge-server/internal/references/shortnames"
	"github.com/kayushkin/llm-bridge-server/internal/server"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// enableMessaging opens the short names, messaging and google_messages_web
// modules and serves them at /short-names/, /messaging/ and
// /google-messages-web/. multichat runs only with messaging.synapse_url set,
// and gmessages-web-bridge only with
// google_messages_web.appservice_listen_address set; their routes answer 503
// otherwise. It runs after the people records and message-store are open,
// since multichat calls both. The returned function stops what it started.
func enableMessaging(ctx context.Context, cfg *config.Config, srv *server.Server) (func(), error) {
	var closers []func()
	closeAll := func() {
		for index := len(closers) - 1; index >= 0; index-- {
			closers[index]()
		}
	}
	shortNamesModule, err := shortnames.Module()
	if err != nil {
		return nil, fmt.Errorf("short names: %w", err)
	}
	shortNamesPool, err := openPostgresModule(ctx, cfg.PostgresURL, shortNamesModule)
	if err != nil {
		return nil, fmt.Errorf("short names: %w", err)
	}
	closers = append(closers, func() { shortNamesPool.Close() })
	shortNamesStore := shortnames.New(shortNamesPool)
	shortNamesMux := http.NewServeMux()
	shortnames.RegisterHandlers(shortNamesMux, shortNamesStore)
	srv.MessagingRoutes().EnableShortNames(shortNamesMux)
	log.Printf("postgres: short names open, served at /short-names/")

	running, stop := context.WithCancel(ctx)
	closers = append(closers, stop)
	if err := enableMultichat(running, cfg, srv, shortNamesStore, shortNamesMux, &closers); err != nil {
		closeAll()
		return nil, err
	}
	if err := enableGoogleMessagesWeb(running, cfg, srv, &closers); err != nil {
		closeAll()
		return nil, err
	}
	return closeAll, nil
}

func enableMultichat(ctx context.Context, cfg *config.Config, srv *server.Server, shortNamesStore *shortnames.Store, shortNamesHandler http.Handler, closers *[]func()) error {
	settings := cfg.Settings
	if settings.String(config.SettingMessagingSynapseURL) == "" {
		log.Printf("messaging: multichat is off (%s is empty); /messaging/ answers 503", config.SettingMessagingSynapseURL)
		return nil
	}
	owner := settings.String(config.SettingMessagingOwnerPrincipalID)
	if err := ownership.CheckPrincipalID(config.SettingMessagingOwnerPrincipalID, owner); err != nil {
		return fmt.Errorf("messaging: %w; multichat reads and writes the people records and message-store's as this principal", err)
	}
	module, err := messagingdb.Module()
	if err != nil {
		return err
	}
	pool, err := openPostgresModule(ctx, cfg.PostgresURL, module, postgresstorage.ScanTimestampsInUTC)
	if err != nil {
		return fmt.Errorf("messaging: %w", err)
	}
	*closers = append(*closers, func() { pool.Close() })
	peopleRecords := srv.PeopleRecords()
	if peopleRecords == nil {
		return errors.New("messaging: the people records are not open; multichat's contacts are people there")
	}
	messageStoreHandler := srv.MessageStoreHandlerAs(owner)
	if messageStoreHandler == nil {
		return errors.New("messaging: message-store is not open; multichat's bot accounts and the Messages pages' older chats are its records")
	}
	incoming := srv.IncomingMessagesFeed()
	if incoming == nil {
		return errors.New("messaging: incoming_messages is not open; multichat keeps the messages people send there")
	}
	// message-store answers a merged or superseded id with a redirect, which
	// the pages' reads follow, so this client follows redirects.
	messageStoreClient := &http.Client{Transport: inprocesshttp.Transport{Handler: messageStoreHandler}, Timeout: 30 * time.Second}
	multichat, err := service.Start(ctx, service.Dependencies{
		Database: pool,
		Config: messagingconfig.Config{
			SynapseURL:                       settings.String(config.SettingMessagingSynapseURL),
			MatrixToken:                      settings.String(config.SettingMessagingMatrixToken),
			TelegramBridgeDatabasePath:       settings.String(config.SettingMessagingTelegramBridgeDatabasePath),
			TelegramSelfUserID:               settings.String(config.SettingMessagingTelegramSelfUserID),
			MetaBridgeDatabasePath:           settings.String(config.SettingMessagingMetaBridgeDatabasePath),
			DiscordBridgeDatabasePath:        settings.String(config.SettingMessagingDiscordBridgeDatabasePath),
			DiscordBridgeConfigPath:          settings.String(config.SettingMessagingDiscordBridgeConfigPath),
			WhatsAppBridgeDatabasePath:       settings.String(config.SettingMessagingWhatsAppBridgeDatabasePath),
			GoogleMessagesBridgeDatabasePath: settings.String(config.SettingMessagingGoogleMessagesBridgeDatabasePath),
			SignalBridgeDatabasePath:         settings.String(config.SettingMessagingSignalBridgeDatabasePath),
			DiscordEmojiBotCredentialID:      settings.String(config.SettingMessagingDiscordEmojiBotCredentialID),
			AuthStoreURL:                     cfg.AuthStoreURL,
			AuthStoreToken:                   cfg.AuthStoreToken,
			ShortNamerModelRole:              settings.String(config.SettingMessagingShortNamerModelRole),
			DiscordSignupStoreURL:            settings.String(config.SettingMessagingDiscordSignupStoreURL),
		},
		People:            people.InProcessDirectory{Store: peopleRecords, OwnerPrincipalID: owner, Context: ctx},
		ShortNames:        shortnamer.InProcessStore{Store: shortNamesStore},
		ShortNamesService: api.InProcessService{BaseURL: inprocesshttp.BaseURL, Client: inprocesshttp.Client(shortNamesHandler)},
		ShortNamerModel: shortnamer.RoutedModel{Call: srv.RoutedOneShot, ModelRole: settings.String(config.SettingMessagingShortNamerModelRole),
			MaxTokens: api.ShortNamerMaxTokens},
		MessageStore:          api.InProcessService{BaseURL: inprocesshttp.BaseURL, Client: messageStoreClient},
		IncomingMessages:      incoming,
		BackgroundWorkEnabled: settings.Boolean(config.SettingMessagingBackgroundWorkEnabled),
		SendingEnabled:        settings.Boolean(config.SettingMessagingSendingEnabled),
	})
	if err != nil {
		return err
	}
	srv.MessagingRoutes().EnableMessaging(multichat)
	log.Printf("postgres: messaging open, multichat served at /messaging/ as %s; background work %v, sending %v", owner, settings.Boolean(config.SettingMessagingBackgroundWorkEnabled), settings.Boolean(config.SettingMessagingSendingEnabled))
	return nil
}

func enableGoogleMessagesWeb(ctx context.Context, cfg *config.Config, srv *server.Server, closers *[]func()) error {
	settings := cfg.Settings
	bridgeConfig := googlemessagesweb.Config{
		AppserviceListenAddress: settings.String(config.SettingGoogleMessagesWebAppserviceListenAddress),
		HomeserverURL:           settings.String(config.SettingGoogleMessagesWebHomeserverURL),
		HomeserverDomain:        settings.String(config.SettingGoogleMessagesWebHomeserverDomain),
		OperatorMatrixUserID:    settings.String(config.SettingGoogleMessagesWebOperatorMatrixUserID),
		PublicBaseURL:           settings.String(config.SettingGoogleMessagesWebPublicBaseURL),
		AppserviceToken:         settings.String(config.SettingGoogleMessagesWebAppserviceToken),
		HomeserverToken:         settings.String(config.SettingGoogleMessagesWebHomeserverToken),
		ExtensionToken:          settings.String(config.SettingGoogleMessagesWebExtensionToken),
	}
	if bridgeConfig.AppserviceListenAddress == "" {
		log.Printf("google messages web: off (%s is empty); /google-messages-web/ answers 503", config.SettingGoogleMessagesWebAppserviceListenAddress)
		return nil
	}
	for setting, value := range map[string]string{
		config.SettingGoogleMessagesWebHomeserverURL: bridgeConfig.HomeserverURL, config.SettingGoogleMessagesWebHomeserverDomain: bridgeConfig.HomeserverDomain,
		config.SettingGoogleMessagesWebOperatorMatrixUserID: bridgeConfig.OperatorMatrixUserID, config.SettingGoogleMessagesWebPublicBaseURL: bridgeConfig.PublicBaseURL,
		config.SettingGoogleMessagesWebAppserviceToken: bridgeConfig.AppserviceToken, config.SettingGoogleMessagesWebHomeserverToken: bridgeConfig.HomeserverToken,
		config.SettingGoogleMessagesWebExtensionToken: bridgeConfig.ExtensionToken,
	} {
		if value == "" {
			return fmt.Errorf("google messages web: %s is set and %s is not; the bridge needs both", config.SettingGoogleMessagesWebAppserviceListenAddress, setting)
		}
	}
	module, err := googlemessagesweb.Module()
	if err != nil {
		return err
	}
	pool, err := openPostgresModule(ctx, cfg.PostgresURL, module)
	if err != nil {
		return fmt.Errorf("google messages web: %w", err)
	}
	*closers = append(*closers, func() { pool.Close() })
	listener, err := googlemessagesweb.Start(ctx, pool, bridgeConfig)
	if err != nil {
		return err
	}
	*closers = append(*closers, listener.Close)
	srv.MessagingRoutes().EnableGoogleMessagesWeb(listener.ExtensionHandler(), listener.OperatorHandler())
	log.Printf("postgres: google_messages_web open; extension API at /google-messages-web/, appservice listening on %s", bridgeConfig.AppserviceListenAddress)
	return nil
}

// runMessagingImportCommand runs the import commands of the three modules,
// and reports whether command was one of them.
func runMessagingImportCommand(command string, args []string) bool {
	switch command {
	case "import-messaging":
		importBridgeOwnStoreCmd(command, args, messagingdb.Module, func(ctx context.Context, db *sql.DB, path string) (any, error) {
			return messagingdb.ImportStandaloneDatabase(ctx, db, path)
		})
	case "import-google-messages-web":
		importBridgeOwnStoreCmd(command, args, googlemessagesweb.Module, func(ctx context.Context, db *sql.DB, path string) (any, error) {
			return googlemessagesweb.ImportStandaloneDatabase(ctx, db, path)
		})
	case "import-short-names":
		importBridgeOwnStoreCmd(command, args, shortnames.Module, func(ctx context.Context, db *sql.DB, path string) (any, error) {
			return shortnames.ImportStandaloneDatabase(ctx, db, path)
		})
	default:
		return false
	}
	return true
}
