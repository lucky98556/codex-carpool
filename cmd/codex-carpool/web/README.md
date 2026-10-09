# codex-carpool panel frontend

`index.html`, `styles.css`, and `app.js` are the plugin frontend source of truth.
The Go plugin embeds these files at build time and exposes the finished page at
`/v0/resource/plugins/codex-carpool/panel`. Go owns only the plugin JSON API,
quota ledger, and the small build-time compatibility bridge in `panel.go`.

The frontend calls the existing same-origin management API under
`/v0/management/codex-carpool`. It must not read or write credentials, quota
ledger files, or CPA configuration directly.

For visual work, edit the files in this directory and use `ui-preview/` as the
standalone reference surface. A Linux plugin build is still required to load
the final embedded page in CPA; no CPA source change or additional static-file
deployment is required.

Request-analysis response-ordering and error-reset regressions can be checked
without browser dependencies: `node --test ui-preview/request-analysis-test.cjs`
from the repository root. This does not replace assembled-panel or CPA-hosted
layout verification.

`ip-database.js` owns manual ip2region database checks/updates. It never sends
log IPs to an external service; country labels use browser `Intl.DisplayNames`.
Update polling tests are in `ui-preview/ip-database-test.cjs`. `app.js` owns
the shared IP cache and reads the local database revision when logs refresh
or the database dialog polls. Revision changes invalidate cached locations
and old in-flight replies, including updates made from another browser.
These regressions are in `ui-preview/ip-location-cache-test.cjs`. Both modules
are embedded before `app.js`.
