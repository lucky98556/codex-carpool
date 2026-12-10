# codex-carpool

<!-- Keep the repository preview aligned with the plugin-store logo. -->
<img src="docs/logo.png" alt="Usage Management logo" width="96" height="96">

[简体中文](README.md) | **English**

> A Linux-native CLIProxyAPI / CPA plugin that meters managed API Keys across all CPA models in USD.

![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white)
![Platform](https://img.shields.io/badge/Platform-Linux%20amd64-2f855a)
![License](https://img.shields.io/github/license/lucky98556/codex-carpool)

## Overview

`codex-carpool` owns only actual usage and USD budgets for Keys added to Usage Management. It does not maintain an account pool, read official percentage snapshots, or use multiplier/point accounting. Request excerpts, models, Tokens, cost, and both fixed cycles are recorded in both **Budget enforced** and **Track only** modes; the only difference is whether an over-budget request returns `429`. **Disabled** rejects every model request for the Key while retaining its request log.

CPA remains responsible for credentials and routing. A Key that has not been added keeps CPA's normal behavior. External traffic is ignored and can never be attributed to an added Key.

### Install from a custom plugin-store source

To install this plugin from CPA's plugin store on Linux amd64, add this repository's dedicated source under the existing `plugins:` section of `config.yaml`; do not create a second `plugins:` section:

```yaml
plugins:
  enabled: true
  store-sources:
    - "https://raw.githubusercontent.com/lucky98556/codex-carpool/main/registry.json"
```

Reload CPA's configuration, refresh the plugin store, search for **Usage Management**, and click **Install**. This URL lists only this plugin, not a copy of the official registry; it is a custom source, not an official store listing. The current release provides a Linux amd64 package only; installation from this source is unavailable on other platforms. Keep your existing `plugins.dir` and `plugins.configs` settings rather than replacing them with this abbreviated example.

## Screenshots

These screenshots show the Chinese interface; budgets, models, and usage depend on the deployment.

### Overview and logs

The dashboard combines 5-hour and 7-day budgets, Tokens, today's trend, and an all-Key daily model ranking. Usage, content-block, and runtime logs are available below.

![Usage dashboard, daily model ranking, and logs](docs/screenshots/panel-overview-zh-CN.png)

### Per-Key analysis

The Manage drawer provides time/granularity filters, budget reset times, cost breakdown, Token trends, and request history.

![Per-Key usage analysis](docs/screenshots/key-analysis-zh-CN.png)

### Key policy and independent IP allowlist

The policy editor controls Key state, budgets, concurrency, CPA-supported model selection, and optional access hours. Leave the concurrency limit empty or enter `0` for unlimited access. New requests receive HTTP `429` when the Key reaches the limit, including in Track only mode. The IP allowlist has its own switch and retains its entries when disabled.

![Key budget and model policy](docs/screenshots/key-policy-zh-CN.png)

![Independent IP allowlist](docs/screenshots/ip-whitelist-zh-CN.png)

### Content-regex filter

Search, enable, or disable built-in and custom RE2 expressions; the add-expression form stays visible beneath the scrolling list.

![Content-regex filter settings](docs/screenshots/content-filter-zh-CN.png)

## Features

- Independent fixed 5-hour and 7-day USD cycles per added Key. The first request starts each cycle, later requests never move its boundary, and the whole cycle resets at its boundary. Blank or `0` means unlimited while metering remains active.
- Complete per-model input, cache-read, cache-write, reasoning, and output prices in USD per million Tokens, including synchronized context tiers and identifiable service modes.
- Optional third-party [models.dev](https://models.dev/) synchronization is disabled by default. Enabling it refreshes immediately and every 24 hours, matching CPA's current catalog and model IDs added manually to the rate card; adding a model also queues a refresh. Synchronization dynamically identifies the original lab from model metadata and accepts only that lab's exact-ID entry with complete Token prices; it neither guesses from model-name prefixes nor uses reseller prices. A model removed from CPA no longer stays in sync merely because it has an old synchronized rate; manually added models retain their origin marker. Unmatched manual rates remain, and a failed refresh preserves the complete prior card. models.dev is not official vendor pricing and should be verified before production use.
- Key model allowlists use only CPA's currently supported catalog; model IDs can also be added manually to the rate card for price matching. Each Key has an optional allowlist; an empty selection means unrestricted.
- Missing model rates return `503`; a configured rate with all values set to `0` is free.
- Terminal CPA usage settlement normalizes input, cache reads, cache writes, output, reasoning, and service tier for Codex/OpenAI, Claude/Anthropic, and Gemini before calculating USD. A requested model alias uses that alias's manually configured rate.
- Total Tokens remain counted when CPA reports a total without a complete breakdown. Reliably priced known buckets contribute only their own cost; unclassified Tokens are not estimated. Contradictory buckets or missing buckets that could change a price tier leave the request unpriced. If CPA reports no actual Tokens at all, no fixed Token or USD estimate is substituted.
- A registered Key in Track-only mode still records request excerpts, models, actual Tokens, priced USD cost, CPA AuthID, and both fixed cycles; over-budget requests continue.
- A Disabled Key returns `403` before model, rate, and CPA routing. No model Tokens or cost are produced, while the Key, model, bounded request excerpt, and rejection reason remain in request logs.
- Each added Key has an independent IP allowlist switch, accepting IPv4/IPv6 addresses and CIDR ranges separated by semicolons. It works in both Budget-enforced and Track-only modes; disabling the switch retains its entries. An enabled allowlist rejects missing or nonmatching source IPs and records the rejection. A trusted reverse proxy must overwrite `X-Real-IP`, for example with Nginx `proxy_set_header X-Real-IP $remote_addr;`.
- Content-regex blocking is enabled by default with built-in and custom RE2 expressions. Optional per-Key access hours and hourly, daily, monthly, and yearly usage trends are available.
- The all-Key daily model ranking shows Tokens, priced USD, and request counts. Per-Key request logs have time-range and keyword filters and pagination. The panel shows database and separate usage, content-block, and runtime-log sizes; records older than 30 days are automatically pruned, with effective cleanup recorded in the runtime log.
- Usage logs, per-Key logs, and log details show the searchable client IP. Bundled [ip2region](https://github.com/lionsoul2014/ip2region) IPv4 / IPv6 databases resolve country, region, city and ISP offline, with no external IP lookup provider. A shared, language-independent cache holds at most 2,048 IPs for 7 days. Country labels follow the panel language; region, city and ISP names retain database text. Enrichment never affects request processing, billing, IP recording or allowlists.
- Keyword searches in all three diagnostic log views apply only after clicking Query. Typing, Enter, and clearing the field do not query; paging and automatic refresh reuse the last submitted keywords. The per-Key log dialog retains Enter-to-query and Clear filters.
- CPA-host style isolation for inputs, dialogs, tables, themes, and sticky operation columns.

## Request analysis center

Open **Request analysis** in the top toolbar for all Keys, or from a Key's management drawer for that Key. Fixed controls support the last 24 hours, 7 days, 30 days and custom ranges. The backend aggregates all retained matching terminal requests, not just the visible log page.

- Overview/trends show requests, success/failure/block counts, unique/new IPs, stored total Tokens and priced USD. Ignored usage callbacks are excluded. Success rate includes blocked requests in its denominator; historical prices are not recalculated.
- Common/new source rankings and paged IP details show associated Keys, first/last timestamps in the range, frequency, Tokens and USD. Log drill-down matches IP exactly, with the same Key/time scope, including content interceptions.
- Country/ISP distributions resolve all IPs in the complete range locally, weight by request count and expose coverage and unresolved counts. Country identity uses ISO codes, not translated names. Local/reserved addresses are separate; unknown locations are never guessed. Location is approximate, not an identity or risk verdict.
- Monitoring is enabled by default with a persistent independent switch, regardless of quota state or IP allowlist. Every minute it compares the latest hour with the preceding 7 days. A baseline needs ≥50 requests across ≥3 active days; otherwise it is learning. Common IPs need ≥10 requests across ≥2 active days. New sources are absent from at least one associated Key's baseline, not automatically suspicious.
- Alerts require ≥20 requests from a new IP in the latest hour; or ≥30 requests with IP count ≥twice historical active-hour P95 and ≥4 IPs; or traffic ≥three times historical active-hour request P95 and ≥50 requests. Geography alone never triggers an alert.
- The badge shows the last 24 hours' alert count. The center shows the latest 50 matching alerts plus total count, observed values, baseline, thresholds and log links. Findings for the same Key/type/IP within 6 hours merge; only new findings create a `request_anomaly` runtime log. Disabling monitoring retains history without generating new findings.

No automatic blocking or external notifications. Analysis/baselines depend on retained 30-day request logs; clearing/expiring logs affects this panel, not cumulative usage, existing charges or quota. Buckets use UTC; timestamps display in browser local time. Rules are explainable heuristics, not security verdicts.

## Content-filter scope

- Case-insensitive RE2 rules cover explicit harmful requests in simplified/traditional Chinese, English, Japanese, Korean, Russian, Spanish, French, German, Portuguese, Italian, Arabic, and Hindi. Coverage varies by language; this is not all-language or all-paraphrase detection.
- Multilingual rules target license/payment circumvention, credential theft, malware creation, weapons manufacture, sexual exploitation of minors, and self-harm instructions. Additional Chinese/English patterns cover fraud, privacy abuse, harassment, hateful incitement, sexual violence, explicit pornography generation, terrorism, and human trafficking.
- Face-swap/deepfake rules cover pornographic impersonation, non-consensual nudification, voice/face impersonation scams, and facial/liveness-verification circumvention. Consensual film effects, authorized voice-over, and deepfake detection are not blocked merely by their tool names.
- Categories reference [OpenAI moderation documentation](https://developers.openai.com/api/docs/guides/moderation) and [cybersecurity checks](https://developers.openai.com/api/docs/guides/safety-checks/cybersecurity). These are locally maintained patterns, not an OpenAI-supplied regex catalog, official moderation service, or complete policy implementation. License circumvention is an additional operator restriction; reverse engineering, decompilation, CTFs, and security research alone are not blocked.
- New patterns combine sentence-initial requests with concrete harmful targets to reduce false positives. There is no global research/testing exemption. Regex cannot reliably interpret quotations, negation, context, arbitrary obfuscation, or image pixels. Operators can disable individual rules or add custom expressions.
- On upgrade/restart, new builtins are added without overriding saved global or per-rule switches. Fresh databases default to enabled. Filtering applies only to added Keys, including Track-only Keys; matches return `403` and create dedicated content-block logs. No external moderation calls or request uploads are added.

## Metering flow

```mermaid
flowchart LR
    K["Downstream CPA Key"] --> P{"Added to Usage Management?"}
    P -- No --> N["CPA normal routing; no plugin ledger"]
    P -- Yes --> D{"Key disabled?"}
    D -- Yes --> E403["HTTP 403; log the request"]
    D -- No --> F{"IP allowlist / content regex / schedule / model allowlist"}
    F -- Reject --> E403["HTTP 403"]
    F -- Pass --> R{"Configured model rate?"}
    R -- No --> E503["HTTP 503"]
    R -- Yes --> M{"Budget enforcement enabled?"}
    M -- No --> C["CPA normal routing with settlement marker"]
    M -- Yes --> B{"5-hour or 7-day budget reached?"}
    B -- Yes --> E429["HTTP 429"]
    B -- No --> C
    C --> U["CPA sends the request"]
    U --> S["Terminal CPA callback"]
    S --> L["Count actual total Tokens; price only reliable buckets"]
    L --> W["Write both windows, analytics, and logs"]
```

## Model rate configuration

A new database starts without model rates. Configure and save the rates you need in **Rate settings**, or explicitly enable models.dev price synchronization. Prices use USD per million Tokens. Models without a configured rate are blocked; an explicitly all-zero rate means free. Removing the seed does not clear existing rates; enabled price synchronization continues to update rates under its existing rules.

## Data and security boundary

- Raw CPA API Keys are never persisted; only an HMAC fingerprint and the final four characters are stored.
- Only a bounded user-request excerpt is retained. Image generation reads the JSON `prompt`; image editing reads the multipart `prompt`. Image binaries, Base64 data, system prompts, tool content, and model responses are never stored.
- Client IP recording uses `X-Real-IP` overwritten by trusted Nginx and remains active when the IP allowlist is off. Missing addresses and pre-upgrade logs remain blank. Logs store only the original IP, not location names. Lookups run locally; user IPs, Keys and request content are not sent to external providers.
- The project's free offline data is updated irregularly and is not authoritative real-time location. Databases and their license ship with the plugin, adding about 46 MiB of uncompressed data, without requiring another service. Chinese regions/cities generally use Chinese; other regions generally use English. Only country labels are localized by the browser.

- An unmanaged usage callback is ignored before it can update a managed Key's Token ledger, dollar ledger, or statistics.
- Plugin data is stored in `/CLIProxyAPI/plugins/codex-carpool/data/codex-carpool.db`.
- Existing installations on this dollar-meter schema receive additive columns on startup. Migration from older, different metering schemas is not guaranteed; back up the database before upgrading. A fresh installation creates its own empty database.
- Safe plugin reload checkpoints unresolved callback markers so they can settle at the original request time and rate after reload.
- Budgets settle from actual usage after CPA completes and reports a request. Concurrent requests can pass admission before any one of them settles, so the budget is a settled-usage threshold and a gate for subsequent requests, not a pre-authorized hard cap for one request or concurrent in-flight traffic.
- Concurrency limits require the request lifecycle API introduced in CPA v7.2.103. Each CPA instance reserves one slot per client request, including its internal retries. CPA notifies the plugin to release it on completion, failure or cancellation.
- CPA remains responsible for credentials and scheduling; this plugin does not create or edit account pools.

### IP location database updates

Open **IP database** in the top toolbar to see the source, commit revision, date (data-directory commit time) and size. **Check updates** queries the ip2region project GitHub repository; **Update database** becomes available when database contents differ. Only manual actions contact the internet: no scheduled download and no online IP lookup fallback. GitHub limits or outages do not stop local lookups.

Both XDB files are pinned to one commit and validated for size, Git blob checksum, protocol and index bounds before publication. Updated files live beside the plugin SQLite database under `ip2region/<revision>/`; `current.json` selects the complete IPv4 / IPv6 pair. Successful updates take effect immediately and invalidate location caches without a restart. Failures retain the previous pair; startup loads valid updates, otherwise using bundled data. Checks, updates and failures write runtime logs. Existing client IPs and billed costs are unchanged.

Refreshing logs or opening the database dialog reads the plugin's local revision. Updates made from another browser invalidate this page's old location cache and refresh visible logs and open request-analysis panels. This revision check does not automatically contact GitHub.

## Build environment

- Build on Linux amd64 with Go 1.26.10 or newer, a CGO-capable C compiler, `make`, `zip`, and Git. The minimum Go version is specified in `go.mod`.
- Run on a CPA installation with native-plugin, management-API, and terminal-usage-callback support. No fixed CPA version number is imposed here: verify registration, request interception, settlement callbacks, and the management panel against the CPA version you actually run. Older builds lacking these capabilities cannot load this plugin.

On Debian / Ubuntu Linux amd64, install the system build tools:

```bash
sudo apt-get update
sudo apt-get install -y build-essential make zip git ca-certificates
```

Install Go using the [official Linux instructions](https://go.dev/doc/install), then verify the environment:

```bash
go version
go env GOOS GOARCH CGO_ENABLED
gcc --version
make --version
zip -v
```

The build target must be `linux/amd64`, with `CGO_ENABLED` set to `1`; if it shows `0`, run `export CGO_ENABLED=1` before building. SQLite and the native shared library require CGO and a C compiler. Node.js and Python are not required; on other Linux distributions, install equivalent packages.

## Build

For a fresh checkout:

```bash
git clone https://github.com/lucky98556/codex-carpool.git
cd codex-carpool
```

From the repository root:

```bash
chmod +x build-linux.sh
VERSION=0.8.6 ./build-linux.sh
```

`0.8.6` is the current release example; replace it with the version you are publishing. The script verifies dependencies, runs unit and race tests, runs `go vet`, and creates the shared library, ZIP package and `checksums.txt` required by the plugin store. The library at the ZIP root is named `codex-carpool-v<version>.so`.

## Installation

This example assumes CPA sees `/CLIProxyAPI/plugins` as its plugin directory. For 1Panel / Docker, mount the host plugin directory there and persist the data directory. Back up the database before upgrading and avoid loading two shared libraries with the same plugin ID.

```bash
VERSION=0.8.6
install -D -m 0755 \
  "dist/codex-carpool_${VERSION}.so" \
  "/CLIProxyAPI/plugins/linux/amd64/codex-carpool_${VERSION}.so"

mkdir -p /CLIProxyAPI/plugins/codex-carpool/data
chmod 700 /CLIProxyAPI/plugins/codex-carpool/data
```

CPA only loads the plugin:

```yaml
plugins:
  enabled: true
  dir: /CLIProxyAPI/plugins
  configs:
    codex-carpool:
      enabled: true
      priority: 100
```

After restarting CPA, confirm that **Usage Management** is registered and enabled in Plugin Management. Open the panel and send a test request to verify the log and actual Token settlement. After verifying the new file and database backup, move any older same-ID shared libraries out of the scan directory. Keep the data directory writable.

## First setup

1. Open **Usage Management** in CPA's management panel, or visit `/v0/resource/plugins/codex-carpool/panel`.
2. Click **Sync CPA models** and verify the catalog comes from the running CPA installation.
3. Open **Rate settings** and either maintain the complete prices manually or enable models.dev price synchronization. Unmatched aliases remain manually configurable.
4. Add a Key, select its state, allowed models, optional access hours, and 5-hour and 7-day USD budgets. Blank or `0` means unlimited. Track-only mode still calculates both windows and reliably priced cost without over-budget rejection; Disabled rejects every model request while retaining request logs.
5. If needed, configure and independently enable addresses or ranges under **Manage → IP allowlist**; it also applies without budget enforcement.
6. Check actual Tokens and priced USD in usage logs, then inspect per-Key analysis, the daily model ranking, and runtime logs.

## Management routes

| Method | Route | Purpose |
| --- | --- | --- |
| GET / PUT | `/v0/management/codex-carpool/setup` | Plugin retention and runtime settings |
| GET | `/v0/management/codex-carpool/summary` | Key dollar windows, settled Tokens, and status |
| GET / POST / PUT / DELETE | `/v0/management/codex-carpool/keys` | Managed-Key policies |
| PUT | `/v0/management/codex-carpool/keys/ip-whitelist` | Independent per-Key IP allowlist and switch |
| POST | `/v0/management/codex-carpool/keys/reset?key_id=...` | Reset one Key's dollar usage while keeping logs |
| GET | `/v0/management/codex-carpool/analysis?key_id=...` | Per-Key settled Token analysis |
| GET | `/v0/management/codex-carpool/model-ranking` | All-Key daily model ranking |
| GET / DELETE | `/v0/management/codex-carpool/logs?key_id=...` | Usage-log query and clear |
| GET | `/v0/management/codex-carpool/ip-locations?ip=...&lang=zh` | Offline locations for up to 20 repeated `ip` parameters; `lang` remains compatible but does not change raw database data |
| GET | `/v0/management/codex-carpool/ip-database` | Local ip2region database and check/update status |
| POST | `/v0/management/codex-carpool/ip-database/check` | Manually start an asynchronous database-update check |
| POST | `/v0/management/codex-carpool/ip-database/update` | Manually download and validate the IPv4 / IPv6 database pair |
| GET | `/v0/management/codex-carpool/log-storage` | Database and three log-class sizes |
| GET / DELETE | `/v0/management/codex-carpool/operation-logs` | Runtime-log query and clear |
| GET / PUT | `/v0/management/codex-carpool/content-filter` | Forbidden-phrase settings |
| GET / DELETE | `/v0/management/codex-carpool/forbidden-logs` | Forbidden-phrase log query and clear |
| GET / PUT | `/v0/management/codex-carpool/models` | CPA model catalog synchronization |
| GET / PUT | `/v0/management/codex-carpool/rates` | Complete per-model Token prices |
| PUT | `/v0/management/codex-carpool/rate-sync` | Toggle models.dev price synchronization |

## Release checks

- Unmanaged Keys still use CPA's normal scheduler.
- A model without a rate returns `503`; a configured all-zero rate is free.
- Reaching either USD window returns `429` until the window recovers.
- A terminal callback counts actual total Tokens in logs and both windows; incomplete buckets show only reliably priced cost, never a guess derived from the total.
- A registered Track-only Key still applies content, schedule, model, and rate checks and accumulates Tokens, cost, and both windows; only over-budget rejection is skipped.
- A Disabled Key returns `403` for every model while its request log retains the Key, model, request excerpt, and `key_disabled` reason.
- An enabled IP allowlist admits only listed source IPs; switching between Budget-enforced and Track-only does not change its switch.
- The panel shows each log class's size; records older than 30 days are pruned automatically, and an effective cleanup leaves a runtime-log entry.
- External traffic never appears in managed-Key statistics.
- Rates, policies, dollar ledgers, and logs survive a CPA restart.

## License

Released under the repository [LICENSE](LICENSE).
