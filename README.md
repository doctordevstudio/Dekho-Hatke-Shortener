# Dekho Hatke Shortener — Go backend

Personal link-shortener / "unlock link" backend. Go (standard library only, no dependencies), Firebase Realtime Database, Cloudflare Turnstile, Telegram alerts, full admin panel.

> **Read this first**
> 1. **I could not compile this code** — the build environment I worked in has no Go toolchain and no internet. I reviewed it carefully and cross-checked every identifier and import, but treat the first `go build` as a real test. If it prints an error, send me the message and I will fix it.
> 2. **AdSense risk.** Google can treat traffic that is pushed through shortener steps as invalid/incentivised traffic, which can get an AdSense account disabled. By default the site therefore **does not show ads to visitors who are inside a shortener session** (`adsInGate:false` in `assets/config.js`). Do not tell people to click ads, do not place ads on `/go/` pages. Keep the finance content genuinely useful; that is what gets monetisation approved.
> 3. The flow depends on your website appearing in Google for the phrase in **Settings → Search phrase** (default `Dekho Hatke Finance Tools`). Submit `sitemap.xml` to Search Console first and wait until the site is indexed.

---

## 1. How it works

```
 (A) Direct short link                         (B) Partner website (API)
 user opens dekhohatke.com/xyznd               user clicks "Generate" on your other site
        │  /go/ page, clicks Generate                  │ your server calls POST /api/v1/sessions
        ▼                                               ▼
 POST /api/v1/public/start  ──────────────►  session created (fingerprint + IP, 20 min)
        │                                               │ response contains search_query/search_url
        ▼                                               ▼
 new tab opens Google: "Dekho Hatke Finance Tools"  (same on both flows)
        ▼
 user clicks dekhohatke.com in the results → every page calls POST /api/v1/gate/state with the browser fingerprint
        ▼ server finds the open session for that fingerprint → step 1 of N, server-side timer
 Next page → … → last page: Cloudflare Turnstile + "Generate Link"
        ▼ POST /api/v1/gate/finish  (server checks: session, steps, elapsed ≥ min seconds, Turnstile)
 (A) browser is redirected to the destination      (B) browser shows "verified"; your server calls
                                                       POST /api/v1/sessions/{id}/verify → valid:true + destination
```

Checks (reduced from 4 to 3): **1) fingerprint session exists, 2) server-side time/steps, 3) Turnstile.** IP is only compared and flagged (`⚠ IP` in the panel); enable *Strict IP* in Settings if you want to reject mismatches (can break mobile users switching networks).

Session rules
* Lives **20 minutes** from creation. If the user already arrived on your site, it is extended by a **10-minute grace** (so it never expires while someone is mid-way). Both values are editable.
* All state is in Firebase, so refreshes, ad clicks, back button, or a Render restart do not lose progress.
* Status: `pending` (created) → `active` (arrived) → `completed` or `failed` (expired).

Traffic classification: every page view posts the fingerprint. If an open session exists → "via shortener", otherwise → **organic**. Unique visitors are counted by fingerprint.

---

## 2. Firebase setup (5 min)

1. https://console.firebase.google.com → create project → **Build → Realtime Database → Create database** (choose a region near Render, e.g. Singapore).
2. **Rules** tab → paste `database.rules.json` → Publish. (It denies all client access and defines the indexes: `sessions.open/k_link/k_status/k_fp`, `events.sid/k_ty/k_link`.) The backend uses a service account, which bypasses rules.
3. **Project settings → Service accounts → Generate new private key** → save as `serviceAccount.json`. Never commit it.
4. Copy the database URL, e.g. `https://myproj-default-rtdb.asia-southeast1.firebasedatabase.app`.

Data is never deleted by the application: links/keys/admins/blocks are **disabled**, not removed.

## 3. Cloudflare Turnstile

Cloudflare dashboard → **Turnstile → Add widget** → hostname `dekhohatke.com` → mode *Managed* → copy **Site key** and **Secret key** (set as env vars below, or paste in the admin panel → Settings).

## 4. Deploy on Render (free web service)

1. Push this folder to a **private** GitHub repo (`serviceAccount.json` is git-ignored).
2. Render → **New → Web Service** → connect repo. Settings:
   * Runtime **Go**; Build command `go build -ldflags "-s -w" -o app .`; Start command `./app`
   * Instance type **Free**; Health check path `/health`
   (`render.yaml` in this folder does the same: **New → Blueprint**.)
3. **Environment** variables:

| Variable | Value |
|---|---|
| `GO_VERSION` | `1.23.4` (any ≥ 1.22) |
| `FIREBASE_DB_URL` | database URL from step 2.4 |
| `FIREBASE_SERVICE_ACCOUNT_JSON` | paste the whole JSON **or** use a *Secret File* named `serviceAccount.json` (read from `/etc/secrets/serviceAccount.json`) |
| `ORIGIN_SECRET` | long random string (e.g. `openssl rand -hex 32`) — see §6 |
| `ADMIN_USERNAME`, `ADMIN_PASSWORD` | creates the first admin on first boot (min 10 chars). Remove `ADMIN_PASSWORD` afterwards |
| `SITE_URL` | `https://dekhohatke.com` |
| `TZ` | `Asia/Kolkata` (controls "today/yesterday" boundaries) |
| `TURNSTILE_SITE_KEY`, `TURNSTILE_SECRET_KEY` | from §3 |
| `ALLOWED_ORIGINS` | optional, comma-separated extra browser origins |

4. After deploy open `https://<your-service>.onrender.com/health` → `{"ok":true,...}`.
5. **UptimeRobot** → New monitor → HTTP(s) → URL `https://<your-service>.onrender.com/health` → every **5 minutes** (keeps the free instance awake; `/health` never touches the database and bypasses the origin lock).

Run locally: `export FIREBASE_DB_URL=... ADMIN_USERNAME=admin ADMIN_PASSWORD=change-me-please; go run .` then open `http://localhost:8080/admin/`.

## 5. Connect the website (Cloudflare Pages)

Deploy the **static site zip** to Cloudflare Pages (see its README). In *Pages → Settings → Variables and Secrets* add
`BACKEND_URL = https://<your-service>.onrender.com` and secret `ORIGIN_SECRET` (same value as Render). The bundled `_worker.js` then serves:

* `https://dekhohatke.com/api/*` and `/admin` → your Render service (browsers never see the Render address)
* `https://dekhohatke.com/xyznd` → the short-link landing page

Admin panel: **`https://dekhohatke.com/admin/`**.

## 6. Hiding the Render IP / DDoS protection

* **Origin lock:** with `ORIGIN_SECRET` set, every request except `/health` must carry the header `X-DH-Origin: <secret>`, which only your Cloudflare Worker adds. Anyone hitting the `onrender.com` URL directly gets a plain 404. The Worker also strips Render's identifying response headers and passes the real visitor IP (`CF-Connecting-IP`) so logs and rate limits work. Never publish the `onrender.com` URL anywhere (only UptimeRobot needs it, for `/health`).
* **In-app protection:** per-IP token-bucket limits on every route (auto-ban for 10 min after sustained abuse), global concurrency cap (250 in-flight, then 503), 64 KB body limit, strict server timeouts, login lockout (8 failures / 15 min per IP, 10 per username), IP/fingerprint deny-list in the admin panel, bounded page-key cardinality so random URLs cannot bloat the database.
* **Recommended Cloudflare settings:** Security → Bots → Bot Fight Mode ON; Security → WAF → Rate limiting rule: `/api/*` → 60 requests / 10 s per IP → Block; add a WAF *skip* rule for your partner server's IPs on `/api/v1/sessions*` if Cloudflare challenges server-to-server calls. If under attack: *Security level → Under Attack*.
* The free Render instance has 512 MB RAM; no stateful data lives there except the in-memory index of currently open sessions (rebuilt from Firebase at boot).

## 7. Admin panel

Login (username + password, PBKDF2-SHA256, rate-limited, every attempt logged with IP + fingerprint + user-agent), then:

| Page | What you get |
|---|---|
| **Dashboard** | Today / Yesterday / 7d / 30d / All time / **custom range**: sessions created, users arrived, **completed, pending, failed (expired)**, completion rate, avg completion time, redeemed, shortener vs organic visitors, daily charts, device, country, source, hour-of-day |
| **Links** | Create link: **redirect link, number of pages, minimum seconds (server-side), custom code (optional), search phrase override, direct-link toggle, optional Telegram bot token + chat id**. Short URL is generated like `dekhohatke.com/xyznd`. Edit / disable (never deleted). Per-link totals in the list |
| **Link detail** | All the dashboard stats **for that one link** (today/yesterday/all/custom), pages that got traffic from it, paginated sessions, CSV export |
| **Sessions** | Paginated list with filters (status, date range), click for the full timeline (every event), steps with time spent, IPs, fingerprint, user-agent; block IP/fingerprint in one click; CSV export |
| **Live** | Open sessions right now (auto-refresh) |
| **Traffic** | Organic vs via-shortener: unique visitors and page views for today/yesterday/all/custom, and a paginated per-page table (which pages got traffic) |
| **Event log** | Every server-side event (create, arrive, each page view, advance, early attempts, captcha fail, complete, expire, redeem, API auth fail, settings changes…), filterable, paginated |
| **Login log** | All admin login attempts |
| **Security** | IP / fingerprint deny-list (disable instead of delete) |
| **Settings** | Session minutes, grace minutes, default pages/seconds, search phrase + engine, step pages pool, Strict IP, Turnstile keys, **multiple Telegram bots, each with multiple admin chat IDs and per-event toggles (session started / user arrived / completed / failed), Test button**, **partner API keys**, **admin users** |

Telegram: create a bot with @BotFather, send it `/start` from each admin account, get each chat id from `https://api.telegram.org/bot<TOKEN>/getUpdates`. Notifications are queued with retry and rate-limit handling. Per-link Telegram (set while creating a link) receives *everything* for that link.

Statistics semantics: counters are atomic server-side increments (no full data download). Sessions are attributed to the **day they were created** (so created = completed + failed + pending for any range). "Unique visitors" for a multi-day range = sum of daily uniques; the "All time" figure is the true all-time unique count (by fingerprint).

## 8. Using the shortener on multiple websites

Each partner website gets its own API key (admin → Settings → Partner API keys). The key is used **only from the partner's server**, never in browser code.

1. Create a link in the admin panel (e.g. destination = the file / page you want to unlock). Note the code, e.g. `xyznd`.
2. Copy `partner-sdk/dh-client.js` to the partner website.
3. Copy one server example (`server-node.js`, `server-php.php`, `server-python.py`) and set `DH_API=https://dekhohatke.com/api/v1` and `DH_KEY=<key>`. It exposes `/dh/start`, `/dh/status`, `/dh/verify`.
4. Add a button:
```html
<script src="/dh-client.js"></script>
<button id="gen">Generate Link</button>
<script>
document.getElementById('gen').onclick = () => DekhoShortener.start({
  code: 'xyznd', startUrl: '/dh/start', statusUrl: '/dh/status', verifyUrl: '/dh/verify',
  onStatus: s => document.title = 'Step ' + s.step + '/' + s.pages,
  onSuccess: r => location.href = r.destination      // r.valid === true, verified server-side
});
</script>
```
What happens: the browser fingerprint goes to *your* server → `POST /api/v1/sessions` (with the user's IP) → the response contains `search_query`/`search_url` → a new tab opens the search → the user clicks dekhohatke.com and completes the steps → your page polls status → when completed your server calls `/verify` with the fingerprint; `valid:true` means grant access. A session can be redeemed **once** (`consume:false` lets you re-check).

The fingerprint function in `dh-client.js` is byte-identical to the one on dekhohatke.com — **do not modify it**, otherwise the hashes will not match.

Known limitation: privacy browsers that randomise canvas/WebGL (Brave, Firefox with fingerprint protection, some in-app browsers) produce a different hash on each site, so those users cannot complete a session. This is inherent to fingerprint matching; it affects a small share of users.

## 9. Firebase data layout

```
settings, links/{id}, link_codes/{code}, link_totals/{linkId}
sessions/{id}              indexed: open, k_link, k_status, k_fp   (ids are time-ordered)
events/{id}                indexed: sid, k_ty, k_link
stats/daily/{date}/..., stats/total/..., stats/link/{id}/daily|pages|pages_total, stats/pages/{date}/{page}, stats/pages_total
uv/…, uvp/…, uvall/…, uvl/…, uvla/…      unique-visitor markers (conditional writes)
admins, admin_sessions, login_attempts, apikeys, blocks
```
Admin lists are paginated with key/composite-key cursors (`limitToLast` + `endAt`), so only the requested page is downloaded.

## 10. Troubleshooting

| Symptom | Fix |
|---|---|
| Build error | Send me the message; ensure `GO_VERSION` ≥ 1.22 |
| `firebase auth failed` | Wrong/expired service account JSON or DB URL region mismatch |
| `PERMISSION_DENIED … Index not defined` in logs | Paste `database.rules.json` into Realtime Database rules |
| `/api/...` returns 404 JSON/HTML from Render | `ORIGIN_SECRET` differs between Render and Cloudflare Pages |
| 503 "service is waking up" | Free instance was asleep — UptimeRobot prevents this |
| Gate bar never appears | Visitor's fingerprint differs between the two sites (privacy browser), session expired, or Strict IP is on |
| Turnstile always fails | Hostname not added to the widget, or secret key wrong |
