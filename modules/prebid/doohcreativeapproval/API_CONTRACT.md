# DOOH Creative Approval API Contract

`prebid.doohcreativeapproval` sends at most one background bulk POST per hook invocation for creatives that need a decision or refresh. The publisher should handle repeated requests idempotently. Multiple PBS processes can request the same creative independently.

## Matching

PBS computes the following key using the lowercase hexadecimal SHA-256 digest. The separator is the single byte `0x1f`.

```text
creative_approval_id = "v1:" + sha256(account_id + "\x1f" + bidder + "\x1f" + bid.crid)
```

`account_id` is the PBS account ID or an empty string when no account is available. The same ID can appear in requests to a different approval service if the publisher changes endpoint or headers. PBS keeps cache entries and concurrent lookups separate for each combination of endpoint and headers.

## Request

Send the request directly to an HTTP or HTTPS endpoint that accepts JSON. PBS does not follow redirects. Each distinct non-exempt bidder and creative ID appears at most once in a batch. Bids without a usable `bid.crid` are filtered locally and omitted from the request. Array order is unspecified.

```json
{
  "account_id": "acct",
  "creatives": [
    {
      "creative_approval_id": "v1:a2cc688015cc5588bcfb3d83e9cc5d4c635e019afb5efab8914bc95746f4bb87",
      "bidder": "appnexus",
      "creative_id": "cr-123",
      "ad_id": "ad-1",
      "campaign_id": "camp-1",
      "advertiser_domains": ["example.com"],
      "categories": ["IAB1"],
      "cat_tax": 6,
      "media_type": "video",
      "width": 1920,
      "height": 1080,
      "duration": 15,
      "deal_id": "deal-1",
      "iurl": "https://example.com/preview.jpg"
    }
  ]
}
```

Each creative includes `creative_approval_id`, `bidder` and `creative_id`. The remaining fields are optional review metadata from the first matching bid.

## Response

Return a 2xx response with at most 1 MiB (1,048,576 bytes) of JSON. Echo the exact `creative_approval_id` for each requested creative. PBS matches results only by this key.

```json
{
  "creatives": [
    {
      "creative_approval_id": "v1:a2cc688015cc5588bcfb3d83e9cc5d4c635e019afb5efab8914bc95746f4bb87",
      "status": "approved"
    }
  ]
}
```

| Status | Later auctions | Next refresh interval |
| --- | --- | --- |
| `approved` | Keep | `approved_ttl_seconds` |
| `rejected` | Remove | `rejected_ttl_seconds` |
| `pending` | Remove | `pending_ttl_seconds` |

PBS ignores unsolicited IDs. A missing result, duplicate ID or unsupported status invalidates only the affected decision. A timeout, non-2xx response, oversized body or malformed JSON makes the entire lookup unusable.

## Refresh behavior

The auction uses cached decisions immediately. Unknown creatives stay pending until a usable response arrives. An unusable result preserves the last decision and permits a retry after `pending_ttl_seconds`. A subsequent matching auction triggers that retry.

Each process coalesces concurrent refreshes. When `max_concurrent_lookups` is reached, PBS issues a hook warning and skips new lookups. A later auction can try again immediately. See [module configuration and cache behavior](README.md) for setup, eviction and outage handling.
