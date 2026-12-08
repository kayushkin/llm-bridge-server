// sign-in-store make-link <principal_id> prints a one-time sign-in link for a
// principal: the way back in from a shell on this host when nobody can sign
// in any other way.
//
// sign-in-store runs inside llm-bridge-server, and this command keeps the
// name and arguments the standalone service's own command had, so the
// buttons, prompts and scripts that run it keep working. It asks the
// bridge's POST /sign-in/sign-in-links for the link, with the service token,
// acting as an administrator, so the link is sent_by operator and made_by
// that administrator. With the bridge down there is no link this way;
// `llm-bridge-server make-sign-in-link` writes one into Postgres itself.
//
// It runs from a login shell (sudo -iu), which has none of the bridge unit's
// environment, so its settings are read from a host-local file as well as
// the environment: ~/.config/sign-in-store/make-link.env, or the file
// SIGN_IN_STORE_MAKE_LINK_SETTINGS_FILE names. The file must be readable
// and writable by its owner alone, and holds KEY=value lines, read and never
// sourced, that set only these:
//
//	SIGN_IN_STORE_MAKE_LINK_BRIDGE_URL                         the bridge's address
//	SIGN_IN_STORE_MAKE_LINK_BRIDGE_TOKEN_FILE                  a file, owner-only, with an LLMBRIDGE_SERVICE_TOKEN= line
//	SIGN_IN_STORE_MAKE_LINK_BRIDGE_ADMINISTRATOR_PRINCIPAL_ID  the administrator the link is made as
//
// The link goes to standard output. One line on standard error says it was
// made through llm-bridge-server; the consolidation landing reads that line
// to check which store made a link.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/kayushkin/llm-bridge-server/internal/access/signin"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

const usage = "usage: sign-in-store make-link <principal_id>"

func main() {
	if len(os.Args) != 3 || os.Args[1] != "make-link" {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	homeDirectory, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "make-link: %v\n", err)
		os.Exit(1)
	}
	link, address, madeBy, err := makeLinkFromCommandLine(context.Background(), servicesettings.ProcessEnvironment(), homeDirectory, os.Args[2])
	if err != nil {
		fmt.Fprintf(os.Stderr, "make-link: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(signin.HostShellLinkMessage(link, address))
	fmt.Fprintf(os.Stderr, "make-link: %s\n", madeBy)
}
