# API reference

Base URL (public): `https://dekhohatke.com/api/v1` (proxied by the Cloudflare Worker to Render).
All bodies are JSON. Errors: `{"ok":false,"error":"message"}` with an HTTP status.

## Health
`GET /health` → `{"ok":true,"uptime_s":123}` — no auth, no database access. Use it for UptimeRobot.

## Partner API (server-to-server) — header `X-API-Key: dhk_…`
Rate limit: 20 req/s per key (burst 60).

### Create a session
`POST /sessions`
```json
{ "code":"xyznd", "fingerprint":"<64 hex from dh-client.js>", "fpx":"optional short description",
  "ip":"203.0.113.5", "user_agent":"Mozilla/5.0 …", "country":"IN",
  "return_url":"https://partner.example/done", "ref":"your own reference" }
```
Response
```json
{ "ok":true, "session_id":"1733…", "status":"pending", "existing":false,
  "search_query":"Dekho Hatke Finance Tools", "search_url":"https://www.google.com/search?q=…",
  "site_url":"https://dekhohatke.com", "pages":3, "expires_at":1733000000000, "expires_in_ms":1200000, "grace_ms":600000 }
```
If the same fingerprint already has an open session for that link, it is returned with `"existing":true`.
Errors: 400 bad fingerprint / return_url, 401 key, 403 blocked, 404 link not found/disabled, 429 too many open sessions from the IP.

### Get status
`GET /sessions/{id}` →
`{"ok":true,"session_id":"…","status":"pending|active|completed|failed","step":2,"pages":3,"completed":false,"redeemed":false,"expires_in_ms":845000}`

### Verify & redeem
`POST /sessions/{id}/verify` body `{"fingerprint":"<same hash>","consume":true}` →
```json
{ "ok":true, "valid":true, "session_id":"…", "destination":"https://final.example/file", "fingerprint":"…",
  "link":{"code":"xyznd","title":"…"}, "completed_at":1733000000000, "elapsed_ms":61234, "ip":"203.0.113.5", "consumed":true }
```
`valid:false` with `reason`: `fingerprint_mismatch`, `not_completed`, `already_redeemed`, `link_missing`. `consume:false` checks without redeeming.

## Browser API (used by dekhohatke.com pages; no auth, rate-limited per IP)

| Endpoint | Purpose |
|---|---|
| `GET /public/link?code=xyznd` | title/pages for the landing page (404 if disabled) |
| `POST /public/start` `{code,fp,fpx}` | start a **direct** session (6/min per IP); returns same shape as *Create a session* |
| `POST /gate/state` `{fp,fpx,path,ref}` | called on every page view. `mode:"none"` (organic), `"gate"` (show step bar) or `"goto"` (user must open `path`). Counts the page view as organic or via-shortener |
| `POST /gate/advance` `{fp,step}` | move to the next step; `425 {remaining_ms}` if too early |
| `POST /gate/finish` `{fp,token}` | final step: validates steps, total elapsed ≥ min seconds and Turnstile token; direct links return `{"dest":"…"}`, partner sessions return `{"return":"…","fp":"…"}` |

`gate/state` response (gate mode): `{"mode":"gate","step":2,"total":3,"remaining_ms":8000,"last":false,"next":"/blog/…/","expires_ms":1100000}`; on the last step also `ts_site` (Turnstile site key) and `min_left_ms`.

## Admin API (cookie session `dh_admin`, header `X-DH-Admin: 1` on writes)
`POST /admin/api/login` · `POST /admin/api/logout` · `GET /admin/api/me`
`GET /admin/api/dashboard?range=today|yesterday|7d|30d|all|custom&from=YYYY-MM-DD&to=YYYY-MM-DD`
`GET|POST /admin/api/links` · `GET|PUT /admin/api/links/{id}?range=…`
`GET /admin/api/sessions?status=&link=&from=&to=&cursor=&limit=` · `GET /admin/api/sessions/{id}`
`GET /admin/api/events?type=&link=&cursor=&limit=` · `GET /admin/api/logins` · `GET /admin/api/live`
`GET /admin/api/traffic?range=…&type=org|sh&q=&page=&per=` · `GET /admin/api/traffic/summary`
`GET /admin/api/export/sessions?link=&from=&to=` (CSV, up to 10,000 rows)
`GET|PUT /admin/api/settings` · `POST /admin/api/telegram/test`
`GET|POST /admin/api/apikeys` · `POST /admin/api/apikeys/{id}/active`
`GET|POST /admin/api/admins` · `POST /admin/api/admins/{user}/password|disabled`
`GET|POST /admin/api/blocks` · `POST /admin/api/blocks/{id}/active`

Paginated responses: `{"ok":true,"items":[…],"next":"<cursor>"}` — pass `next` as `cursor` to get older rows.
