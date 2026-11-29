#!/usr/bin/env python3
"""Score workers/shared/bridgeauth's tests by breaking the package on purpose.

The scoring engine lives in scripts/sabotage.py. This file is only the case list:
one edit per mechanism the suite is meant to pin.

    python3 scripts/sabotage-bridgeauth.py [--diffs|--crosstable]

Every job binary hands its service principal token to StampRequestsToBridge once,
early in main, and from then on every call it makes to llm-bridge-server carries
the token because the process-wide default transport does. In the scheduler repo
the same mechanism was kanbanclient's StampRequestsToKanbanStore, scored by four
cases in sabotage-kanbanclient.py. When the code moved here on consolidation those
cases' needles matched nothing, so they moved with it on 2026-11-29 and were
re-aimed at this file. The case names say "the bridge" where they said
"kanban-store"; the edits are the same edits.

    Seen red, 2026-11-29: 2/4, exit 1. The one test then (the host check) missed
        a stamp put on http.DefaultClient alone, because http.Get uses that
        client, and an unset token replacing the default transport.
    Score after TestAClientLeftOnTheDefaultTransportGetsTheToken and
        TestAnUnsetTokenLeavesTheDefaultTransportAlone: 4/4, both controls
        behaved, exit 0. Cross-table: 0 of 3 tests reddened by no case.
"""

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from sabotage import Case, score  # noqa: E402
from consolidated_layout import SHARED, package  # noqa: E402

TARGETS = [SHARED / "bridgeauth" / "bridgeauth.go"]
PACKAGES = [package(SHARED / "bridgeauth")]


CASES = [
    # ---- controls ----
    Case(
        "CONTROL known-positive: the token is never put on any request",
        [('cloned.Header.Set(AuthorizationHeader, "Bearer "+t.token)',
          '_ = t.token')],
    ),
    Case(
        "CONTROL known-negative: reword the refusal of a URL with no host",
        [('"bridgeauth: %q is not a URL with a host, so requests to llm-bridge-server cannot be authenticated: %v"',
          '"bridgeauth: %q has no host, so calls to llm-bridge-server cannot carry the token: %v"')],
        expected_unnoticed="prose in an error nothing asserts on word for word; the harness must not call this a catch",
    ),

    # ---- the stamp (moved from sabotage-kanbanclient.py, card 9106aa50) ----
    Case(
        "the stamp drops its host check, so the bridge's token goes to every service",
        [("if !strings.EqualFold(request.URL.Host, t.host) {",
          "if false && !strings.EqualFold(request.URL.Host, t.host) {")],
    ),
    Case(
        "the stamp is put on http.DefaultClient only, so a client left on the default transport sends no token",
        [("http.DefaultTransport = &hostScopedTransport{host: parsed.Host, token: servicePrincipalToken, base: http.DefaultTransport}\n"
          "\thttp.DefaultClient.Transport = http.DefaultTransport",
          "http.DefaultClient.Transport = &hostScopedTransport{host: parsed.Host, token: servicePrincipalToken, base: http.DefaultTransport}")],
    ),
    Case(
        "the stamp accepts a URL with no host, and scopes the token to the empty host",
        [('if err != nil || parsed.Host == "" {', "if err != nil {")],
    ),
    Case(
        "an unset token still replaces the default transport",
        [('func StampRequestsToBridge(bridgeURL, servicePrincipalToken string) error {\n\tif servicePrincipalToken == "" {\n\t\treturn nil\n\t}\n',
          "func StampRequestsToBridge(bridgeURL, servicePrincipalToken string) error {\n")],
    ),
]


if __name__ == "__main__":
    sys.exit(score(TARGETS, PACKAGES, CASES))
