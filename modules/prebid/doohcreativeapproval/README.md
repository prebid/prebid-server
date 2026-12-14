# DOOH Creative Approval

`prebid.doohcreativeapproval` filters bids before winner selection on requests with an OpenRTB `dooh` object. Site and app requests bypass the module. When filtering is active, a bid needs a cached `approved` decision or an explicit bidder exemption to compete.

The publisher's approval service owns the durable decisions. PBS caches them in each process and refreshes them outside the auction.

## Hook setup

Enable the module in the host configuration and include both stages in the execution plan.

```yaml
hooks:
  enabled: true
  modules:
    prebid:
      doohcreativeapproval:
        enabled: true
        timeout_ms: 100
        cache_size_bytes: 10485760
        max_concurrent_lookups: 8
        approved_ttl_seconds: 3600
        rejected_ttl_seconds: 300
        pending_ttl_seconds: 60
  host_execution_plan:
    endpoints:
      /openrtb2/auction:
        stages:
          processed_auction_request:
            groups:
              - timeout: 100
                hook_sequence:
                  - module_code: prebid.doohcreativeapproval
                    hook_impl_code: dooh-creative-approval
          all_processed_bid_responses:
            groups:
              - timeout: 100
                hook_sequence:
                  - module_code: prebid.doohcreativeapproval
                    hook_impl_code: dooh-creative-approval
```

`processed_auction_request` resolves the account settings once and passes them to `all_processed_bid_responses` in the auction's module context. The second hook filters bids and starts any needed background lookup. Omitting either stage leaves bids unfiltered.

## Account configuration

Configure the approval service for each PBS account. The account ID identifies the configuration scope and can differ from the OpenRTB publisher ID. If there is no account, PBS sends an empty `account_id`. Use separate accounts for publishers that make independent decisions.

```json
{
  "hooks": {
    "modules": {
      "prebid": {
        "doohcreativeapproval": {
          "endpoint": "https://publisher.example.com/creative-approval",
          "headers": {
            "Authorization": "Bearer token"
          },
          "exempt_bidders": ["house"]
        }
      }
    }
  }
}
```

- Set `enabled` to `false` to disable filtering for an account. Omit `endpoint` to inherit the host URL. An explicitly blank account endpoint on an enabled module produces a hook failure with the account ID.
- A different endpoint requires its own headers. PBS never copies host credentials to an account's replacement URL. Account headers replace the full header set. Use `{}` to clear inherited headers.
- `exempt_bidders` replaces the host list. Names are case-insensitive. Use `[]` to clear all exemptions.
- Accounts can override `timeout_ms` and the three status TTLs. The HTTP timeout applies only to the background request.
- The host controls `cache_size_bytes` (minimum 524288) and `max_concurrent_lookups` across all accounts in the process.

**Check the hook outcomes when deploying.** If neither the host nor the account supplies an endpoint, the first hook warns and stays inactive. Invalid account settings produce a PBS module failure. PBS can continue the auction without filtering when a hook fails or times out. When the account permits debugging, send a test request with `test: 1` and check `response.ext.prebid.modules.errors` and `response.ext.prebid.modules.warnings`.

## Auction behavior

| Bid or cached decision | Current auction | Background lookup |
| --- | --- | --- |
| Exempt bidder | Keep | None |
| Missing or blank `bid.crid` | Remove and warn | None |
| First seen or evicted | Remove as pending | Request a decision |
| Approved | Keep | Refresh when due |
| Rejected or pending | Remove | Refresh when due |

PBS normally rejects an empty `bid.crid` during bidder validation, before the approval hook. The hook also filters non-exempt bids with a missing or whitespace-only ID if they reach this stage.

The same PBS account, bidder and `bid.crid` identify a creative. Bidders must use a new ID when the creative changes. PBS does not inspect the markup or media to detect changes.

The module coalesces lookups for the same creative. If all lookup slots are busy, PBS reports how many refreshes it skipped in a hook warning. Existing decisions still apply. New creatives stay filtered, and a later auction can retry as soon as a slot opens.

## Refresh and retention

A status TTL determines when the next matching bid can trigger a refresh. The current auction keeps using its original decision. A successful response affects later auctions.

On a timeout, endpoint error or unusable result, PBS retains the last decision and retries on the first matching auction after `pending_ttl_seconds`. A failed refresh does not grant an approval another full approval interval. **During an extended outage, a previously approved creative can continue serving indefinitely** while its entry remains cached.

Changing the endpoint or request headers isolates cached decisions and in-flight work. Each PBS process can independently refresh or evict an entry. Restarting a process clears its cache. There is no cache inspection or invalidation API.

See the [approval API contract](API_CONTRACT.md) for the identity formula and example payloads.

## Verification

Run `go test -race ./modules/prebid/doohcreativeapproval` from the repository root. For an auction check, configure both hooks and a test publisher endpoint. Send a DOOH bid with a new creative ID and have the endpoint approve it. The first auction should suppress the bid. Send the same creative after the lookup completes and verify that it competes without another lookup until its TTL is reached.
