# AGENTS.md

<!-- Generated from the Prebid Server maintainers' adapter review rules.
Do not edit by hand: the maintainers regenerate it when the rules change. -->

Guidance for contributors to Prebid Server, and for the coding agents they work
with, on bid adapter pull requests: a new adapter, a new alias, or a change to
an existing adapter. It lists every check in the maintainers' adapter review, so
you can meet each one before you open the PR.

It holds 90 review rules and 46 further checks the review measures, grouped by
area. Each item has a stable id in backticks, and says which PRs it applies to.

Read the published guide,
[Adding a New Bidder](https://docs.prebid.org/prebid-server/developers/add-new-bidder-go.html),
first: it walks through building an adapter, and this file does not repeat it.
This file covers the Go server; Prebid Server Java adapters follow their own
guide.

## Which items apply

- **New adapters**: the PR adds a bidder-info file without `aliasOf`.
- **Aliases**: the PR adds a bidder-info file with `aliasOf`.
- **Changes to ...**: the PR changes that part of an existing bidder: its
  endpoint, request or response code, params, user sync, maintainer, GVL id,
  capabilities, alias parent, bidder-info settings or keys, tests, registration
  lines, `go.mod` or `go.sum`, or core files.
- **Every adapter PR**: the item applies whatever the PR changes.

## Before you open a PR

Run the checks CI runs, and the adapter checks reviewers look at:

```sh
make format                                # gofmt -s -w over the source tree
make formatcheck                           # gofmt -s check, without changes
go vet ./adapters/<bidder>/...
staticcheck ./adapters/<bidder>/...        # honnef.co/go/tools/cmd/staticcheck
go test -race -cover ./adapters/<bidder>/...
go test -cover -run '<JSON test func>' ./adapters/<bidder>/  # JSON tests' own coverage
./validate.sh --nofmt --cov --race 10      # what CI runs
```

`make test adapter=<bidder>` runs one adapter's tests after `make deps`. To
check the running server, build and start it (`go build . && ./prebid-server`),
then check `/info/bidders/<bidder>`, `/bidders/params`, an auction at
`/openrtb2/auction` with `test: 1` built from one of your exemplary fixtures,
and, if you declare user sync, `/cookie_sync` naming your bidder.

## Questions to answer in the PR description

Where one of these applies to your bidder, answering it in the PR description
saves a review round.

- `mock-bids-like-live`: What mtype and cur do your bidder's live bids carry, so
  the exemplary mock responses can be compared with them?
- `endpoint-subdomain-closed-set`: Which values can the varying subdomain of
  your bidder's endpoint take?
- `gzip-support-known`: Does your bidder's endpoint accept gzip-compressed
  request bodies (Content-Encoding: gzip)?
- `maintainer-shared-mailbox`: Is your bidder's maintainer email a shared team
  mailbox rather than one person's address?
- `gvl-id-own-company`: Does the GVL id your bidder declares belong to its own
  company or its umbrella company?
- `usersync-iframe-page-cost`: What does your bidder's iframe sync page load or
  run besides the setuid call?
- `openrtb-version-declared`: Does your bidder's endpoint expect OpenRTB 2.6
  requests?
- `vast-tracking-allowed`: Is it intended that your bidder writes
  modifyingVastXmlAllowed: false, which opts its video bids out of Prebid
  Server's video impression tracking?
- `openrtb-fields-where-endpoint-reads`: Does your bidder's endpoint read the
  privacy fields (GDPR, consent, US privacy), schain and eids where the declared
  OpenRTB version puts them?
- `white-label-is-alias`: Is your bidder a white label of another adapter, and
  if so, can it be added as an alias of that adapter?
- `white-label-only-flag`: Does your bidder exist only to be aliased by white
  labels?
- `new-packages-maintained`: Why is the new dependency needed, and is it
  maintained and widely used?
- `same-code-as-prebidjs`: Does your bidder also have a Prebid.js adapter, and
  under which bidder code?

## The pull request

- `one-bidder-per-pr` (new adapters, aliases): Add at most one new adapter or
  alias per PR.
- `no-unrelated-files` (every adapter PR): Change only files that belong to your
  adapter or alias: its package under `adapters/`, its bidder-info and
  bidder-params files, its imp struct in `openrtb_ext/`, its registration lines
  and its tests.
- `adapter-core-separate` (changes to core files or core code in a registration
  file): Keep core changes out of a PR that changes a bidder. Open a core change
  as its own PR.
- `go-mod-unchanged` (changes to `go.mod`/`go.sum`): Do not change `go.mod` or
  `go.sum` in an adapter PR.
- `no-duplicate-library` (new adapters, changes to request code or
  `go.mod`/`go.sum`): Do not add a dependency that duplicates a library the
  project already uses for the same purpose, such as logging.
- `new-packages-maintained` (new adapters, changes to request code or
  `go.mod`/`go.sum`): Make any new dependency a maintained and widely adopted
  package, and say in the PR why it is needed.
- `no-competing-pr` (new adapters, aliases): Check that no other open PR adds
  the same bidder-info file. If one does, say in your PR how the two relate.
- `no-duplicate-pr` (every adapter PR): Check that no other open PR makes the
  same change to the same bidder files. If one does, say which of the two should
  go ahead.
- `server-builds-and-starts` (new adapters, aliases, changes to the endpoint,
  request code, response code, params, tests, user sync, capabilities,
  bidder-info settings or an alias's parent): Make sure Prebid Server builds and
  starts with your change.
- `ci-passes` (every adapter PR): Make the PR's CI checks pass, `gofmt`
  formatting included.
- `author-responsive` (every adapter PR): Respond when reviewers contact you on
  the PR or by email. A PR whose author cannot be reached after several attempts
  is closed.

What the review also measures:

- `pr-description-read` (every adapter PR): Write the facts reviewers would
  otherwise ask for (gzip support, OpenRTB version, white-label status, why a
  setting is needed) in the PR description or a PR comment: the review reads the
  description, comments and review threads, and answers found there close the
  question.
- `other-prs-same-files` (every adapter PR): Expect the review to list other
  open PRs that change the same bidder files, and to ask how yours relates to
  them.

## Bidder code and registration

- `bidder-code-six-char-unique` (new adapters, aliases, changes to registration
  lines): Choose a bidder code whose first six characters differ from those of
  every other bidder code, aliases included.
- `same-code-as-prebidjs` (new adapters): If your bidder also has a Prebid.js
  adapter, use the same bidder code in both.
- `adapter-registered` (new adapters): Register a new adapter in
  `openrtb_ext/bidders.go` and `exchange/adapter_builders.go`.
- `registration-alphabetical` (new adapters, changes to registration lines):
  Keep the entries in those registration lists in alphabetical order.

What the review also measures:

- `registration-order-case-insensitive` (new adapters, changes to registration
  lines): Place your entry in `coreBidderNames`, in the `BidderName` constants
  of `openrtb_ext/bidders.go` and in the adapter builders map of
  `exchange/adapter_builders.go` in alphabetical order, compared without regard
  to case.
- `shared-hosts-and-mail-domains` (new adapters, aliases): If existing bidders
  already call your endpoint or `extra_info` hosts, or use your maintainer mail
  domain, expect to be asked whether your bidder should be an alias of one of
  them; say how they relate in the PR.
- `shared-gvl-id` (new adapters, aliases, changes to the GVL id): If another
  bidder already declares your GVL id, say how the two companies relate.
- `listed-and-params-served` (new adapters, aliases, changes to params or
  bidder-info settings): Make sure a running Prebid Server lists your bidder at
  `/info/bidders/<bidder>` with the capabilities you declare, and serves its
  params schema at `/bidders/params`.

## Bidder-info file (`static/bidder-info/<bidder>.yaml`)

- `bidder-info-yaml-extension` (every adapter PR): Give the file a `.yaml`
  extension, not `.yml`.
- `bidder-info-file-name-case` (new adapters, aliases): Use the same case in the
  file name as in the bidder code.
- `bidder-info-no-blank-lines` (new adapters, aliases, changes to bidder-info
  settings): Leave no blank lines in the file.
- `bidder-info-known-keys` (new adapters, aliases, changes to bidder-info
  settings or bidder-info keys): Use only keys that Prebid Server reads, nested
  keys included.
- `maintainer-shared-mailbox` (new adapters, aliases, changes to the
  maintainer): Set `maintainer.email` to a shared team mailbox (a group
  distribution list) that someone monitors, not one person's address.
- `maintainer-email-verified` (new adapters, aliases, changes to the
  maintainer): Make sure the maintainer mailbox receives mail from outside your
  company and that someone answers it: the maintainers write to it to confirm it
  works, and expect a reply.
- `gvl-id-listed` (new adapters, aliases, changes to the GVL id): If you declare
  `gvlVendorID`, make it an id that names a vendor in the current IAB Global
  Vendor List.
- `gvl-id-own-company` (new adapters, aliases, changes to the GVL id): Use your
  own company's GVL id (or your umbrella company's), never that of a partner or
  another company you work with.
- `openrtb-version-declared` (new adapters, changes to bidder-info settings or
  request code): If your endpoint takes OpenRTB 2.6 requests (for example, your
  adapter sends a 2.6 version header), declare `openrtb: version: 2.6`. Without
  it, Prebid Server moves GDPR, consent, US privacy, schain, eids and the
  rewarded flag to their 2.5 `ext` locations before calling your adapter.
- `vast-tracking-allowed` (new adapters, aliases, changes to bidder-info
  settings or capabilities): If you declare video, do not set
  `modifyingVastXmlAllowed: false` unless you mean to opt your video bids out of
  Prebid Server's video impression tracking, which host companies depend on. If
  you do mean it, say why in the PR.

What the review also measures:

- `bidder-info-parses` (new adapters, aliases, changes to bidder-info settings):
  Make the file parse as a YAML mapping, and write booleans such as
  `whiteLabelOnly` as `true` or `false`, not as strings.
- `alias-copied-keys` (aliases, changes to an alias's parent): In an alias's
  file, leave out keys Prebid Server copies from the parent anyway; the review
  lists each key an alias sets to its parent's value.
- `vast-tracking-in-effect` (new adapters, aliases, changes to bidder-info
  settings or capabilities): Know what `modifyingVastXmlAllowed` is in effect
  for your bidder: an alias that leaves it out takes its parent's value, and any
  other bidder that leaves it out has `false`.
- `gvl-id-current` (new adapters, aliases, changes to the GVL id): Use a GVL id
  that the current IAB TCF Global Vendor List has and has not deleted; the
  review reads the company name the list gives for it.

## Aliases and white labels

- `white-label-is-alias` (new adapters): If your adapter is essentially a copy
  of another adapter, or of a provider marked `whiteLabelOnly`, add it as an
  alias of that adapter (`aliasOf` in its bidder-info) instead of copying the
  code.
- `white-label-only-flag` (new adapters, changes to bidder-info settings): If
  your adapter exists only to be aliased by white labels, set `whiteLabelOnly:
  true` in its bidder-info.
- `alias-no-repeated-parent-values` (aliases, changes to an alias's parent): In
  an alias's bidder-info, set only the values that differ from its parent's.
- `breaking-alias-parent-switch` (changes to an alias's parent or params):
  Switching a bidder code between alias and standalone, or changing its parent,
  is a breaking change when its effective params change. Such a change is merged
  only in a major release.

What the review also measures:

- `similarity-to-other-adapters` (new adapters): Expect the review to measure
  how much of your adapter's code is found in other adapters (string contents
  and renamed identifiers aside). If most of it matches one adapter, or a
  `whiteLabelOnly` provider, you will be asked whether your bidder should be its
  alias.

## Endpoint

- `endpoint-reachable` (new adapters, aliases, changes to the endpoint): Make
  every endpoint you declare live: it answers a plain POST (`curl -i --location
  --request POST <endpoint>`). An error status such as 400 counts as an answer;
  an unresolvable host or a 404 does not.
- `auction-reaches-bidder` (new adapters, aliases, changes to the endpoint,
  request code or an alias's parent): Make sure a simple auction sent through
  Prebid Server reaches your bidder's server. An error status or a 204 with no
  body is an expected answer to such a test request.
- `endpoint-host-fixed` (new adapters, aliases, changes to the endpoint or
  params): Keep the endpoint host fixed. Put macros and bidder params in the URL
  path or query string, not the host; the only exception is a subdomain from a
  closed set (next item).
- `endpoint-subdomain-closed-set` (new adapters, aliases, changes to the
  endpoint or params): If a subdomain varies per request, take its value from a
  small closed set, chosen through a bidder param declared as an enum.
- `endpoint-https` (new adapters, aliases, changes to the endpoint): Prefer an
  https endpoint, as the guide asks of bidding servers. Prebid Server also
  accepts http.
- `gzip-support-known` (new adapters, aliases, changes to the endpoint): Say
  whether your endpoint accepts gzip-compressed request bodies
  (`Content-Encoding: gzip`). If it does, you can declare `endpointCompression:
  gzip` in the bidder-info.
- `openrtb-fields-where-endpoint-reads` (new adapters, changes to bidder-info
  settings): Make sure your endpoint reads the privacy fields (GDPR, consent, US
  privacy), schain and eids where your declared OpenRTB version puts them:
  top-level under 2.6 (`regs.gdpr`, `user.consent`, `source.schain`,
  `user.eids`), their `ext` locations otherwise (`regs.ext.gdpr`,
  `source.ext.schain`, `user.ext.eids`). GPP stays at `regs.gpp` either way.

What the review also measures:

- `endpoint-startup-valid` (new adapters, aliases, changes to the endpoint):
  Make your endpoint, macros included, pass Prebid Server's startup check of
  adapter endpoints, so the server starts with your bidder enabled.
- `endpoint-answers-pbs-requests` (new adapters, aliases, changes to the
  endpoint, request code or params): Make your endpoint answer the requests
  Prebid Server sends: each exemplary fixture's request body (with `test: 1`)
  and headers, sent to the URL your adapter builds for it, with any path or
  query your adapter adds. The review sends them several times, some seconds
  apart.
- `endpoint-reads-body` (new adapters, aliases, changes to the endpoint or
  request code): Expect the review to compare your endpoint's answer to a valid
  request with its answer to a body that is not JSON. An endpoint that answers
  both alike shows nothing about how it handles your adapter's requests.
- `endpoint-gzip-consistent` (new adapters, aliases, changes to the endpoint):
  If you declare `endpointCompression: gzip`, make your endpoint decompress gzip
  bodies and answer them as it answers the same request uncompressed, not with a
  415.
- `endpoint-tls` (new adapters, aliases, changes to the endpoint): Serve https
  with a certificate that a standard public CA list (Mozilla's) trusts and whose
  names cover your endpoint host.
- `endpoint-test-values` (new adapters, aliases, changes to the endpoint or
  request code): Expect your endpoint to be called with your fixtures' test
  values, and with path and query placeholders left out. A 204 for an unknown
  account is an answer; say in the PR if a live account id is needed for a bid.
- `extra-info-urls` (new adapters, aliases, changes to the endpoint): If your
  adapter sends requests to URLs in `extra_info`, make those URLs answer the
  fixtures' requests as the main endpoint does.
- `host-placeholder-enum` (new adapters, aliases, changes to the endpoint or
  params): If a bidder param fills a host placeholder, feed it from exactly one
  param whose schema is an `enum`, so the set of hosts is closed and every value
  can be checked.
- `posted-curl-requests` (new adapters, aliases, changes to the endpoint): If
  you post curl examples in the PR, put each in a fenced code block with an
  inline JSON body sent to your declared endpoint, and the status it got after
  it. Leave out credentials; write any secret value as a placeholder such as
  `<publisherId>`. The review sends these requests again and compares the
  answers.

## Bidder params

- `params-schema-matches-struct` (new adapters, changes to params): Make the
  bidder-params JSON schema (`static/bidder-params/<bidder>.json`) and the imp
  struct in `openrtb_ext/` describe the same params.
- `params-schema-required-are-properties` (new adapters, changes to params):
  Make every name in the schema's `required` list one of its `properties`.
- `params-closed-set-enum` (new adapters, changes to params): Declare a param
  that takes one of a closed set of values as an `enum` in the schema.
- `params-string-or-int` (new adapters, changes to params): Give a param that
  may arrive as either a string or a number the type `jsonutil.StringInt` in the
  imp struct.
- `breaking-newly-required-param` (changes to params): Making an existing param
  required is a breaking change, merged only in a major release.
- `breaking-param-type-change` (changes to params): Changing an existing param's
  type is a breaking change, merged only in a major release.

What the review also measures:

- `params-struct-decodes-schema` (new adapters, changes to params): Give each
  schema property a struct field with exactly that JSON name (the `json` tag),
  and a Go type that decodes every value the schema allows: an `integer` can
  arrive as `1.0`, and a number does not decode into a Go `string`.
- `params-change-diff` (changes to params or an alias's parent): Expect the
  review to list every params change against the base: added or removed
  properties, names added to `required`, changed types and enums. Keep existing
  publishers' params valid.
- `params-blank-values` (new adapters, changes to params or tests): Make the
  schema refuse the empty and whitespace-only values your adapter would treat as
  blank. The review tries each string param with `""` and single whitespace
  characters; in Prebid Server's validator `\s` and `\S` cover only ASCII
  whitespace, so `minLength: 1` with pattern `\S` still accepts a non-breaking
  space.

## Building requests (`MakeRequests`)

- `no-redundant-param-checks` (new adapters, changes to request code): Do not
  re-check bidder params that the schema already enforces, such as an empty
  value for a required param with `minLength`.
- `no-repeat-core-work` (new adapters, changes to request code): Do not repeat
  validation or mapping that Prebid Server core does before calling your
  adapter, such as validating the endpoint URL, validating banner and video
  objects, or reading params from `imp.ext.prebid.bidder` as well as
  `imp.ext.bidder`.
- `no-check-undeclared-media-types` (new adapters, changes to request code or
  capabilities): Do not check for media types your bidder-info does not declare:
  Prebid Server removes them before calling your adapter.
- `no-check-declared-platform` (new adapters, changes to request code or
  capabilities): Do not check that the request carries a platform (site, app or
  dooh) your bidder-info declares: Prebid Server calls your adapter only for a
  declared platform.
- `no-check-empty-imps` (new adapters, changes to request code): Do not check
  for a request with no impressions: Prebid Server calls your adapter only with
  at least one valid impression.
- `shared-memory-not-mutated` (new adapters, changes to request code or response
  code): Do not modify data shared with other adapters. Your adapter receives a
  shallow copy of the request with its own copy of the imp slice, so the objects
  reached through them (such as `imp.Banner` or `request.Site`) are shared: copy
  one before you change it.
- `request-content-type` (new adapters, changes to request code): Set
  `Content-Type` on your requests (`application/json;charset=utf-8` for an
  OpenRTB body). Prebid Server does not add it.
- `app-headers-forwarded` (new adapters, changes to request code or
  capabilities): If you declare app support, forward the device's User-Agent and
  IP (as `X-Forwarded-For`) to your endpoint as headers.

What the review also measures:

- `code-sites-read` (new adapters, changes to request code, response code or
  capabilities): Expect reviewers to read each of these in your adapter:
  `encoding/json` calls, discarded marshal errors, `len(request.Imp) == 0`, nil
  checks on `Banner`/`Video`/`Native`/`Audio` and on `Site`/`App`/`DOOH`, empty
  seatbid checks, `SeatBid[0]`, status-code comparisons, reads of
  `imp.ext.prebid.bidder`, `url.Parse`, empty-param checks, writes through
  shared objects, and every `return` in `MakeRequests` and `MakeBids`.

## Handling responses (`MakeBids`)

- `no-check-empty-response` (new adapters, changes to request code or response
  code): Do not add checks for a response with no seatbids or no bids: Prebid
  Server core handles that case.
- `makebids-every-seatbid` (new adapters, changes to response code): Read every
  seatbid in your server's response. Reading only the first, or refusing a
  response with more than one, drops or refuses bids.
- `burl-auction-price` (new adapters, changes to request code or response code):
  If you substitute `${AUCTION_PRICE}` in `adm` and `nurl`, substitute it in
  `burl` too.
- `bid-prices-net` (new adapters, aliases): Return net prices. Neither your docs
  page nor your PR should say that the bids your endpoint returns carry gross
  prices.

What the review also measures:

- `undeclared-bid-types` (new adapters, changes to response code or
  capabilities): Do not give a bid a media type your bidder-info declares on no
  platform (from `mtype` alone, for example): Prebid Server never asked you for
  it.
- `makebids-request-data` (new adapters, changes to response code or tests):
  Know that the JSON test framework calls `MakeBids` with only the method, URI
  and body of the request: a branch that needs `RequestData.ImpIDs`, or an empty
  `Uri`, is reached only by Go unit tests.

## Go code

- `use-jsonutil` (new adapters, changes to request code or response code):
  Marshal and unmarshal JSON with `jsonutil.Marshal` and `jsonutil.Unmarshal`,
  not the `encoding/json` functions.
- `no-needless-json-roundtrips` (new adapters, changes to request code or
  response code): Do not marshal or unmarshal JSON more often than you need to.
- `marshal-errors-returned` (new adapters, changes to request code or response
  code): Return every marshal error instead of discarding it.
- `errors-returned-with-bids` (new adapters, changes to request code or response
  code): Return your errors together with the bids you could build; drop
  neither.
- `error-construction` (new adapters, changes to request code or response code):
  Build errors with `errors.New` for fixed text and `fmt.Errorf` for formatted
  text, using `%w` when wrapping another error. The error lines of the guide's
  sample `Builder` are fine as written.
- `nil-checks` (new adapters, changes to request code or response code): Check
  that a pointer is not nil before reading through it.
- `use-core-helpers` (new adapters, changes to request code or response code):
  Use the helpers Prebid Server provides instead of your own versions, such as
  `adapters.CheckResponseStatusCodeForErrors`,
  `adapters.IsResponseStatusCodeNoContent` and `openrtb_ext.GetImpIDs`.
- `current-major-imports` (new adapters, changes to request code or response
  code): Import Prebid Server packages from the module's current major version
  path, as `go.mod` names it (`github.com/prebid/prebid-server/vN/...`).

What the review also measures:

- `vet-and-staticcheck` (new adapters, changes to request code, response code or
  tests): Make `go vet` and staticcheck (default checks) clean on your adapter
  package and its subpackages.
- `race-free-tests` (new adapters, changes to request code, response code or
  tests): Make your adapter's tests pass under `-race`, with no network and with
  only a temporary folder writable.

## Tests

- `json-tests-pass` (new adapters, changes to request code, response code or
  tests): Make your JSON framework tests and params tests pass.
- `test-endpoint-fake` (new adapters): Build the adapter in your tests with an
  obviously fake endpoint, not one of your real hosts (your endpoint or an
  `extra_info` URL), so the tests need no change when the real endpoint does.
- `json-framework-coverage` (new adapters, changes to tests, request code or
  response code): Get your coverage from JSON framework tests
  (`adapterstest.RunJSONBidderTest`) wherever possible. Lines that only Go unit
  tests reach do not count as covered, though the unit tests may stay.
- `paths-covered-except-marshal` (new adapters, changes to tests, request code
  or response code): Give your adapter's normal paths sensible coverage in JSON
  tests. You need not test the errors the guide exempts: from encoding JSON
  (`Marshal`), from `url.Parse`, and from templates within `MakeRequests` or
  `MakeBids`.
- `unmarshal-errors-covered` (new adapters, changes to tests, request code or
  response code): Cover unmarshal error paths in JSON tests, for example with
  `imp.ext` or `imp.ext.bidder` set to something other than an object.
- `exemplary-per-media-type` (new adapters, changes to capabilities or tests):
  Add an exemplary JSON test for each media type and each platform your
  bidder-info declares, DOOH included, covering each declared combination of the
  two.
- `consistent-fixtures` (new adapters, changes to tests): Make each JSON fixture
  match what it claims to test: its name says what it tests, an app request has
  no site object, a multi-imp test has several imps, currencies agree, and no
  test duplicates another.
- `fixtures-run` (new adapters, changes to tests): Make every JSON file under
  your adapter's test folder a fixture the JSON framework runs, or one a Go test
  reads by path.
- `fixture-params-validate` (new adapters, changes to tests or params): In
  exemplary and video fixtures, give every imp an `ext.bidder` that passes your
  params schema.
- `mock-bids-like-live` (new adapters, changes to the endpoint, request code or
  params): Give exemplary mock responses the bid shape your live endpoint
  returns: `mtype` and currency as your endpoint sends them.
- `multi-format-mtype-fixture` (new adapters, changes to tests, request code or
  response code): If your adapter sets a bid's media type from `mtype`, add a
  JSON test with a multi-format imp and a bid carrying `mtype`.
- `mixed-valid-invalid-bids-fixture` (new adapters, changes to tests, request
  code or response code): Add a JSON test whose response mixes valid and invalid
  bids, showing the valid bids are still returned.
- `params-test-coverage` (new adapters, changes to params or tests): Add
  `params_test.go`, covering every enum value, an invalid value, the empty
  string and `minLength`.
- `params-test-validates-own-schema` (new adapters, changes to params or tests):
  In `params_test.go`, validate against your bidder's own params schema, and
  write it so that each valid case must be accepted and each invalid case
  rejected.

What the review also measures:

- `fixture-folders` (new adapters, changes to tests): Put JSON tests only in the
  folders the framework runs: `exemplary`, `supplemental`, `amp`, `video` and
  `videosupplemental`, under a root a `RunJSONBidderTest` call passes.
- `fixtures-parse-and-unique` (new adapters, changes to tests): Make every JSON
  test parse, and do not keep two files with the same content.
- `fixtures-set-what-is-compared` (new adapters, changes to tests): Set what the
  framework compares only when a fixture sets it: the expected request headers,
  the currency of expected responses, and the status of each mock response.
- `fixtures-declared-media-types` (new adapters, changes to tests or
  capabilities): Use imps whose media types your bidder-info declares on the
  request's platform. Prebid Server removes the others before calling your
  adapter, so a fixture with them tests a request your adapter never gets.
- `exemplary-expects-bids` (new adapters, changes to tests or capabilities): In
  each exemplary test for a platform and media type, expect a bid of that type
  for an imp of that type.
- `params-test-shape` (new adapters, changes to params or tests): Write the
  params test cases as string literals in lists named `valid…Params` and
  `invalid…Params` (or `[]string{…}` lists a `range` iterates), and validate
  them with your own bidder's constant, failing the test when a valid case is
  rejected or an invalid one accepted.
- `first-fixture-is-realistic` (new adapters, aliases, changes to tests or
  params): Make the first exemplary fixture for a platform and media type you
  declare carry params your endpoint recognises: the review's sample auction
  uses that fixture's first imp.
- `coverage-split` (new adapters, changes to request code, response code or
  tests): Expect coverage to be measured twice, for all tests and for the JSON
  tests alone, with each uncovered error branch classed by the call it handles
  (marshal, unmarshal, template, `url.Parse`, other) and by whether it is in
  `Builder`.

## User sync

- `usersync-cookie-sync-entry` (new adapters, aliases, changes to user sync): If
  you declare user sync, make sure a `/cookie_sync` request naming your bidder
  returns a sync URL for it.
- `usersync-redirect-reaches-setuid` (new adapters, aliases, changes to user
  sync): Make a redirect sync URL answer promptly with a 302 (not a hang, a 200
  or a 204), with redirects that end at the setuid URL exactly as Prebid Server
  supplied it, scheme and host included, and the user id macro replaced by your
  real user id.
- `usersync-cookie-entry` (new adapters, aliases, changes to user sync): After
  the sync reaches setuid, the `uids` cookie holds an entry for your bidder with
  the user id you sent.
- `usersync-iframe-sets-cookie` (new adapters, aliases, changes to user sync):
  Make an iframe sync URL answer promptly (not a hang or a 404) with markup that
  calls the setuid URL exactly as Prebid Server supplied it, with your user id.
  If the browser reports that call as a CORS error, opening the same setuid URL
  directly still sets your cookie entry.
- `usersync-iframe-page-cost` (new adapters, aliases, changes to user sync):
  Keep any extra syncing inside your iframe page light, so it does not slow the
  page.
- `usersync-gpp-macros` (new adapters, aliases, changes to user sync): Pass the
  privacy values Prebid Server supplies in your usersync URL, GPP included:
  `{{.GDPR}}`, `{{.GDPRConsent}}`, `{{.USPrivacy}}`, `{{.GPP}}` and
  `{{.GPPSID}}`.

What the review also measures:

- `sync-entry-macros` (new adapters, aliases, changes to user sync): Make your
  sync URL carry the setuid URL Prebid Server supplies (in its query) and the
  privacy macros; the review calls `/cookie_sync` with GDPR off and recognisable
  `gpp`, `gpp_sid` and `us_privacy` values, and checks they reach your URL.
- `sync-both-types` (new adapters, aliases, changes to user sync): If you
  declare both iframe and redirect syncs, make both work: Prebid Server gives
  the iframe sync by default, and the review also follows the redirect sync it
  gives when iframes are excluded.
- `sync-follow-hops` (new adapters, aliases, changes to user sync): Make a
  redirect sync reach setuid in at most 10 redirects, with no cookies set
  beforehand, each `Location` a plain absolute URL, and the user id in place of
  the macro (not `[UID]`, `${UID}`, `{UID}` or empty).
- `sync-iframe-markup` (new adapters, aliases, changes to user sync): Serve the
  iframe sync page as HTML that names the setuid URL's host and path; the review
  lists the scripts, images and iframes it loads.
- `sync-browser` (new adapters, aliases, changes to user sync): Expect the sync
  to be run in a real browser: the page must call Prebid Server's `/setuid` with
  a real user id, and the `uids` cookie entry that call sets is read.

## Documentation (prebid.github.io)

- `docs-pr-linked` (new adapters, aliases, changes to capabilities or the GVL
  id): For a new bidder or alias, or a change to media types, app support or GVL
  id that leaves the docs page out of date, open a docs PR in
  prebid/prebid.github.io and link it from the PR description or a comment on
  the PR.
- `docs-pbs-true` (new adapters, aliases): Set `pbs: true` on your bidder's docs
  page.
- `docs-list-pbs-params` (new adapters, aliases, changes to params): List the
  Prebid Server bidder params on the docs page, not only the Prebid.js ones.
- `docs-param-case` (new adapters, changes to params): Write param names on the
  docs page in the same case as the params schema.
- `docs-params-agree` (new adapters, aliases, changes to params): Mark the same
  params required on the docs page as in the params schema, with compatible
  types.
- `docs-front-matter-current` (new adapters, aliases, changes to capabilities or
  the GVL id): Keep the docs page front matter in step with your bidder-info,
  whether or not the site renders the value: each media type in `media_types`,
  `pbs_app_supported: true` when you support app, and your GVL id in `gvl_id`.
  Take out a media type, app support or GVL id you remove, unless the page also
  documents a Prebid.js adapter that still has it. A new bidder or alias adds
  everything its bidder-info declares.
- `alias-docs-page` (aliases): Give an alias its own docs page.
- `alias-docs-inherited` (aliases, changes to an alias's parent): Make an
  alias's docs page match what it inherits from its parent, bidder params in
  particular, plus its own overrides.

What the review also measures:

- `docs-page-location` (new adapters, aliases, changes to params, capabilities
  or the GVL id): Name the page `dev-docs/bidders/<bidder code>.md` in
  prebid/prebid.github.io, on its default branch or in an open PR.
- `docs-params-table` (new adapters, aliases, changes to params): Give the
  params table a `Scope` column, one row per schema property named exactly as
  the schema names it, `required` in the Scope of each required property, and a
  type that matches the schema.
- `docs-price-wording` (new adapters, aliases): Describe bid prices on the page
  as net, not gross; the review lists every line on the page that names a price
  basis or a currency.
- `docs-media-types-template` (new adapters, aliases, changes to capabilities):
  Write `media_types` as the docs site reads it: banner unless it says
  `no-display`, then each of `video`, `native` and `audio` it names.
- `docs-pr-cross-links` (new adapters, aliases, changes to capabilities or the
  GVL id): Link the docs PR from your Prebid Server PR, or name the Prebid
  Server PR in the docs PR, so the two can be matched.
