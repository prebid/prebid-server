# Threat Model

Prebid Server (Go) runs server-side header bidding. It receives OpenRTB auction requests from Prebid.js, mobile SDKs and AMP pages, fans them out to bidder adapters over HTTP, applies privacy rules, runs the auction and returns bids. It also runs user ID sync (`/cookie_sync`, `/setuid`) and event tracking. A host company operates it and configures accounts, bidders, stored requests and modules.

## Scope

- `endpoints/`, `router/`: the public HTTP endpoints and the admin endpoints.
- `exchange/`, `openrtb_ext/`, `ortb/`, `adapters/`: request validation and enrichment, bidder fan-out, response parsing, the auction and the response.
- `privacy/`, `gdpr/`, `usersync/`: privacy enforcement, activity controls and user ID sync.
- `stored_requests/`, `stored_responses/`, `account/`, `config/`: stored data and configuration loading.
- `floors/`, `currency/`, `bidadjustment/`: price floors, currency conversion and bid adjustments.
- `modules/`, `hooks/`, `analytics/`: host-selected extensions.
- Dependencies, `Dockerfile`, `.github/`: build and release integrity.

Bidder backends, Prebid Cache, ad servers and the browser are separate systems. How this repository handles their data is in scope.

## Assets

- User privacy: identifiers, IP addresses, device and geo data, and the consent signals that govern them.
- Auction integrity: bid prices, currency, floors, deals and targeting.
- Host and account isolation: one account's stored requests, settings and data must not reach another.
- Host infrastructure: the server process, its secrets and configuration, and the internal network it can reach.
- Build and release artifacts.

## Trust Boundaries

**Host configuration is trusted.** The host controls YAML and environment config, account settings, stored requests and responses, bidder endpoint templates, enabled modules and analytics.

**Modules and analytics adapters are semi-trusted.** The host selects them, and they run in process, but they must still respect privacy enforcement and must not crash the server on bad input.

**Everything from the network is untrusted:**

- auction request bodies (`/openrtb2/auction`, `/openrtb2/video`) and AMP query parameters (`/openrtb2/amp`), including every `ext` field;
- the IDs of stored requests and accounts a request names;
- cookie sync bodies, `/setuid` and `/optout` parameters, and the `uids` cookie;
- `/event` and `/vtrack` parameters;
- bidder responses, including `adm`, `nurl`, `burl`, prices, currency and `ext`;
- responses from remote services the host configures, such as currency rates and stored-data HTTP backends.

A bidder endpoint may be compromised or hostile. HTTPS protects the channel, not the content.

**The admin port is internal.** `/debug/pprof/*`, `/currency/rates` and `/version` are served on the admin port, which a host must not expose publicly. Exposing it is a deployment error, not a vulnerability in this repository.

## Security Properties

- **No request reaches outside its intended host.** Request values substituted into bidder endpoint templates (publisher IDs, account IDs, zones and other macros) can't change the scheme, host or port, or inject path segments or query parameters. A request can't make the server call an arbitrary or internal URL.
- **Privacy rules hold.** When GDPR (TCF), US privacy, GPP, COPPA or activity controls deny an action, the data is removed before the bidder request or analytics call is made, and the user sync is skipped. No request field can switch that off unless host or account config allows it.
- **Accounts stay separate.** A request can't load another account's stored data or settings by naming its IDs, unless host config shares them.
- **One bidder can't harm the others.** A hostile response can't change another bidder's bids, alter the auction outcome beyond its own bids, or inject content into another bidder's response fields.
- **The `uids` cookie and `/setuid` keep each bidder's ID separate.** A request can't set an ID for a bidder it doesn't sync for. Redirect targets come from host config, not from request parameters.
- **Debug output is gated.** Bidder requests, responses and headers appear in the response only when host and account config allow debug.
- **Bad input fails the request, not the server.** Malformed or hostile input in a request or bidder response returns an error or drops a bid. It doesn't panic the process, including in adapter goroutines, and doesn't use memory or CPU out of proportion to the configured request size and timeout limits.

## Severity Guidance

- **Critical:** remote code execution, reading server files or secrets, or an unauthenticated request making the server reach arbitrary internal hosts.
- **High:** a privacy bypass that sends personal data or identifiers to a bidder or analytics adapter despite a denying consent signal; cross-account data exposure; a single request that crashes the process.
- **Medium:** manipulating another bidder's bids or the auction outcome; poisoning another bidder's synced ID; an open redirect; resource use far beyond configured limits from one request; a default limit or listener setting that lets one request exhaust the server.
- **Low:** an unsafe default that a host must change to be safe, such as a missing request-size or impression limit, or an admin listener bound to every interface; information in error messages or gated debug output that helps an attacker but doesn't expose personal data or secrets.

## Out of Scope

- Volumetric denial of service (floods of traffic), and limits a host has deliberately raised or removed. Unsafe defaults are in scope; see Severity Guidance.
- An admin port a host has deliberately exposed, or host or account configuration that deliberately allows what it permits (for example debug enabled, or privacy enforcement turned off).
- The content of creatives (`adm`): Prebid Server passes it through to clients, which render it in isolated frames.
- Bugs in bidder backends, Prebid Cache, or client libraries, unless this server causes them.
