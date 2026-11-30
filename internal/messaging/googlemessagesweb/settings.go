package googlemessagesweb

// Config is what the bridge reads in this server. The server declares each
// setting (internal/config, google_messages_web.*) and hands the values in.
type Config struct {
	// AppserviceListenAddress is where Synapse sends appservice
	// transactions: the gateway of the Docker network Synapse runs on, so
	// its container can reach it and the internet cannot. Empty leaves the
	// bridge off.
	AppserviceListenAddress string
	// HomeserverURL is Synapse's client API, as this process reaches it.
	HomeserverURL string
	// HomeserverDomain is the Matrix server name that ends every user id.
	HomeserverDomain string
	// OperatorMatrixUserID is the Matrix account multichat reads and sends
	// as. It is invited to every room, and only its messages are sent on as
	// texts.
	OperatorMatrixUserID string
	// PublicBaseURL is the address the Chrome extension on the Mac uses for
	// the extension API, written into the extension package's config.json.
	PublicBaseURL string
	// AppserviceToken is the as_token in the Synapse registration, which
	// this process sends to Synapse; HomeserverToken the hs_token Synapse
	// sends with each transaction; ExtensionToken the bearer the Chrome
	// extension sends.
	AppserviceToken string
	HomeserverToken string
	ExtensionToken  string
}
