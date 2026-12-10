package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const kUser ctxKey = 100

func adminUser(r *http.Request) string { v, _ := r.Context().Value(kUser).(string); return v }

type Admin struct {
	Username  string `json:"username"`
	Hash      string `json:"hash"`
	Created   int64  `json:"created"`
	Disabled  bool   `json:"disabled"`
	LastLogin int64  `json:"last_login"`
	LastIP    string `json:"last_ip"`
}

type adminSess struct {
	User    string `json:"user"`
	Created int64  `json:"created"`
	Exp     int64  `json:"exp"`
	IP      string `json:"ip"`
	FP      string `json:"fp"`
	UA      string `json:"ua"`
	Revoked bool   `json:"revoked"`
}

type acEnt struct {
	user string
	at   time.Time
}

var (
	acMu     sync.Mutex
	acache   = map[string]acEnt{}
	adminLim = NewLimiter()
	failMu   sync.Mutex
	fails    = map[string]*failRec{}
	dummyPW  = hashPassword("dummy-password-for-timing")
)

type failRec struct {
	n     int
	first time.Time
	until time.Time
}

func lockedOut(key string) bool {
	failMu.Lock()
	defer failMu.Unlock()
	f := fails[key]
	return f != nil && time.Now().Before(f.until)
}

func addFail(key string, max int) {
	failMu.Lock()
	defer failMu.Unlock()
	f := fails[key]
	if f == nil || time.Since(f.first) > 15*time.Minute {
		f = &failRec{first: time.Now()}
		fails[key] = f
	}
	f.n++
	if f.n >= max {
		f.until = time.Now().Add(15 * time.Minute)
	}
	if len(fails) > 50000 {
		fails = map[string]*failRec{}
	}
}

func clearFail(key string) { failMu.Lock(); delete(fails, key); failMu.Unlock() }

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func hLogin(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Username string `json:"username"`
		Password string `json:"password"`
		FP       string `json:"fp"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	ip, ua := clientIP(r), r.UserAgent()
	u := strings.ToLower(strings.TrimSpace(q.Username))
	fp := cleanFP(q.FP)
	attempt := func(ok bool, reason string) {
		enqPut("login_attempts/"+newID(), map[string]any{"t": nowMs(), "user": trunc(u, 40), "ip": ip, "fp": fp, "ua": trunc(ua, 200), "ok": ok, "reason": reason})
		ty := "admin_login_fail"
		if ok {
			ty = "admin_login_ok"
		}
		logEv(ty, nil, ip, fp, ua, map[string]any{"user": trunc(u, 40), "reason": reason})
	}
	if lockedOut("ip:"+ip) || lockedOut("u:"+u) {
		attempt(false, "locked_out")
		writeErr(w, 429, "too many failed attempts, try again in 15 minutes")
		return
	}
	time.Sleep(200 * time.Millisecond)
	var a Admin
	if reUser.MatchString(u) {
		fb.Get("admins/"+u, nil, &a)
	}
	hash := a.Hash
	if hash == "" {
		hash = dummyPW
	}
	ok := checkPassword(q.Password, hash) && a.Hash != "" && !a.Disabled
	if !ok {
		addFail("ip:"+ip, 8)
		addFail("u:"+u, 10)
		attempt(false, "bad_credentials")
		writeErr(w, 401, "invalid username or password")
		return
	}
	clearFail("ip:" + ip)
	clearFail("u:" + u)
	tok := randToken(32)
	now := nowMs()
	if err := fb.Put("admin_sessions/"+sha(tok), adminSess{User: u, Created: now, Exp: now + 12*3600*1000, IP: ip, FP: fp, UA: trunc(ua, 200)}); err != nil {
		writeErr(w, 500, "database error")
		return
	}
	enqPatch("admins/"+u, map[string]any{"last_login": now, "last_ip": ip})
	attempt(true, "ok")
	http.SetCookie(w, &http.Cookie{Name: "dh_admin", Value: tok, Path: "/admin", HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteStrictMode, MaxAge: 12 * 3600})
	writeJSON(w, 200, map[string]any{"ok": true, "user": u})
}

func hLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("dh_admin"); err == nil {
		h := sha(c.Value)
		enqPatch("admin_sessions/"+h, map[string]any{"revoked": true})
		acMu.Lock()
		delete(acache, h)
		acMu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: "dh_admin", Value: "", Path: "/admin", MaxAge: -1, HttpOnly: true})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func sessionUser(h string) string {
	acMu.Lock()
	if e, ok := acache[h]; ok && time.Since(e.at) < 60*time.Second {
		acMu.Unlock()
		return e.user
	}
	acMu.Unlock()
	var s adminSess
	if err := fb.Get("admin_sessions/"+h, nil, &s); err != nil || s.User == "" || s.Revoked || s.Exp < nowMs() {
		return ""
	}
	var a Admin
	if err := fb.Get("admins/"+s.User, nil, &a); err != nil || a.Disabled || a.Hash == "" {
		return ""
	}
	acMu.Lock()
	acache[h] = acEnt{s.User, time.Now()}
	if len(acache) > 500 {
		acache = map[string]acEnt{h: {s.User, time.Now()}}
	}
	acMu.Unlock()
	return s.User
}

func adminAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("dh_admin")
		if err != nil || len(c.Value) < 20 {
			writeErr(w, 401, "login required")
			return
		}
		u := sessionUser(sha(c.Value))
		if u == "" {
			writeErr(w, 401, "login required")
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("X-DH-Admin") != "1" {
			writeErr(w, 403, "bad request")
			return
		}
		if !adminLim.Allow("adm:"+u, 15, 60) {
			writeErr(w, 429, "slow down")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), kUser, u)))
	}
}

func ensureAdmin() {
	if cfg.AdminUser == "" || cfg.AdminPass == "" {
		return
	}
	u := strings.ToLower(cfg.AdminUser)
	ok, err := fb.PutIfAbsent("admins/"+u, Admin{Username: u, Hash: hashPassword(cfg.AdminPass), Created: nowMs()})
	if err != nil {
		fatalf("cannot create first admin: %v", err)
	}
	if ok {
		fmt.Println("first admin created:", u, "(you can remove ADMIN_PASSWORD from env now)")
	}
}

func hMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "user": adminUser(r), "tz": loc.String(), "live": liveCount()})
}

func liveCount() int { S.mu.Lock(); defer S.mu.Unlock(); return len(S.byID) }

// ---------- date helpers ----------

func dayAdd(day string, n int) string {
	t, err := time.ParseInLocation("2006-01-02", day, loc)
	if err != nil {
		return day
	}
	return t.AddDate(0, 0, n).Format("2006-01-02")
}

func dayStartMs(day string) int64 {
	t, err := time.ParseInLocation("2006-01-02", day, loc)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

func resolveRange(q url.Values) (from, to string, all bool) {
	today := dayOf(nowMs())
	switch q.Get("range") {
	case "yesterday":
		y := dayAdd(today, -1)
		return y, y, false
	case "7d":
		return dayAdd(today, -6), today, false
	case "30d":
		return dayAdd(today, -29), today, false
	case "all":
		return "", today, true
	case "custom":
		f, t := q.Get("from"), q.Get("to")
		if reDate.MatchString(f) && reDate.MatchString(t) {
			if f > t {
				f, t = t, f
			}
			if dayStartMs(t)-dayStartMs(f) > 400*86400000 {
				f = dayAdd(t, -400)
			}
			return f, t, false
		}
	}
	return today, today, false
}

func daysBetween(from, to string) []string {
	var out []string
	for d := from; d <= to && len(out) < 420; d = dayAdd(d, 1) {
		out = append(out, d)
	}
	return out
}

func fetchDaily(path, from, to string) map[string]map[string]int64 {
	flushCounters()
	q := url.Values{}
	q.Set("orderBy", jq("$key"))
	q.Set("startAt", jq(from))
	q.Set("endAt", jq(to))
	m := map[string]map[string]int64{}
	if err := fb.Get(path, q, &m); err != nil {
		return map[string]map[string]int64{}
	}
	return m
}

func sumDaily(m map[string]map[string]int64) map[string]int64 {
	t := map[string]int64{}
	for _, d := range m {
		for k, v := range d {
			t[k] += v
		}
	}
	return t
}

func derive(t map[string]int64) map[string]int64 {
	o := map[string]int64{}
	for k, v := range t {
		o[k] = v
	}
	p := o["created"] - o["completed"] - o["failed"]
	if p < 0 {
		p = 0
	}
	o["pending"] = p
	if o["created"] > 0 {
		o["rate_pct"] = o["completed"] * 100 / o["created"]
	}
	if o["sec_n"] > 0 {
		o["avg_sec"] = o["sec_sum"] / o["sec_n"]
	}
	return o
}

var seriesKeys = []string{"created", "started", "completed", "failed", "hit_org", "hit_sh", "uv_org", "uv_sh"}

func buildSeries(daily map[string]map[string]int64, from, to string) []map[string]any {
	var out []map[string]any
	for _, d := range daysBetween(from, to) {
		row := map[string]any{"d": d}
		for _, k := range seriesKeys {
			row[k] = daily[d][k]
		}
		out = append(out, row)
	}
	return out
}

func breakdown(t map[string]int64) map[string]map[string]int64 {
	b := map[string]map[string]int64{"dev": {}, "cc": {}, "src": {}, "hr": {}}
	for k, v := range t {
		for p := range b {
			if strings.HasPrefix(k, p+"_") {
				b[p][strings.TrimPrefix(k, p+"_")] = v
			}
		}
	}
	return b
}

func rangeStats(daily, total string, from, to string, all bool, lid string) (map[string]int64, []map[string]any, map[string]map[string]int64) {
	today := dayOf(nowMs())
	sf, st := from, to
	if all {
		sf, st = dayAdd(today, -59), today
	}
	d := fetchDaily(daily, sf, st)
	var tot map[string]int64
	if all {
		tot = map[string]int64{}
		fb.Get(total, nil, &tot)
	} else {
		tot = sumDaily(d)
	}
	return derive(tot), buildSeries(d, sf, st), breakdown(tot)
}

func hDashboard(w http.ResponseWriter, r *http.Request) {
	from, to, all := resolveRange(r.URL.Query())
	tot, series, bd := rangeStats("stats/daily", "stats/total", from, to, all, "")
	writeJSON(w, 200, map[string]any{"ok": true, "from": from, "to": to, "all": all, "totals": tot, "series": series, "breakdown": bd, "live": liveCount()})
}

// ---------- pagination ----------

func pageQuery(path, order, startAt, endAt, cursor string, limit int) ([]kv, string, error) {
	end := endAt
	extra := 1
	if cursor != "" {
		end = cursor
		extra = 2
	}
	rows, err := fb.Query(path, order, startAt, end, limit+extra)
	if err != nil {
		return nil, "", err
	}
	if cursor != "" {
		for i, r := range rows {
			if r.Sort == cursor {
				rows = append(rows[:i], rows[i+1:]...)
				break
			}
		}
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[len(rows)-1].Sort
	}
	return rows, next, nil
}

func limitParam(q url.Values) int {
	n, _ := strconv.Atoi(q.Get("limit"))
	if n < 1 || n > 100 {
		n = 25
	}
	return n
}

func rangeKeys(q url.Values) (string, string) {
	f, t := q.Get("from"), q.Get("to")
	if reDate.MatchString(f) && reDate.MatchString(t) {
		return pad13(dayStartMs(f)), pad13(dayStartMs(dayAdd(t, 1)) - 1)
	}
	return "", ""
}

// ---------- links ----------

type linkIn struct {
	Title  string  `json:"title"`
	Dest   string  `json:"dest"`
	Pages  int     `json:"pages"`
	MinSec int     `json:"min_sec"`
	Active *bool   `json:"active"`
	Direct *bool   `json:"direct"`
	Query  string  `json:"query"`
	Note   string  `json:"note"`
	Code   string  `json:"code"`
	TG     *LinkTG `json:"tg"`
}

var reBotTok = regexp.MustCompile(`^\d{6,12}:[A-Za-z0-9_-]{20,}$`)
var reChat = regexp.MustCompile(`^(-?\d{4,20}|@[A-Za-z0-9_]{4,40})$`)

func mask(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 6 {
		return "••••"
	}
	return "••••" + s[len(s)-4:]
}

func linkOut(l Link) map[string]any {
	st := getSettings()
	var tg any
	if l.TG != nil {
		tg = map[string]any{"enabled": l.TG.Enabled, "token": mask(l.TG.Token), "chat_id": l.TG.ChatID}
	}
	return map[string]any{"id": l.ID, "code": l.Code, "title": l.Title, "dest": l.Dest, "pages": l.Pages, "min_sec": l.MinSec,
		"active": l.Active, "direct": l.Direct, "query": l.Query, "note": l.Note, "tg": tg, "created_by": l.CreatedBy,
		"created": l.Created, "updated": l.Updated, "short_url": strings.TrimRight(st.SiteURL, "/") + "/" + l.Code}
}

func applyLink(l *Link, in linkIn, old *LinkTG) string {
	st := getSettings()
	in.Dest = strings.TrimSpace(in.Dest)
	if !validHTTPURL(in.Dest) {
		return "redirect link must be a valid http(s) URL"
	}
	l.Dest = in.Dest
	l.Title = trunc(strings.TrimSpace(in.Title), 80)
	if l.Title == "" {
		l.Title = "Untitled link"
	}
	l.Pages = in.Pages
	if l.Pages == 0 {
		l.Pages = st.DefPages
	}
	if l.Pages < 1 || l.Pages > 8 {
		return "pages must be between 1 and 8"
	}
	l.MinSec = in.MinSec
	if l.MinSec < 0 || l.MinSec > 900 {
		return "minimum seconds must be between 0 and 900"
	}
	l.Query = trunc(strings.TrimSpace(in.Query), 100)
	l.Note = trunc(in.Note, 300)
	if in.Active != nil {
		l.Active = *in.Active
	}
	if in.Direct != nil {
		l.Direct = *in.Direct
	}
	if in.TG != nil && in.TG.Enabled {
		t := strings.TrimSpace(in.TG.Token)
		if strings.HasPrefix(t, "••••") && old != nil {
			t = old.Token
		}
		c := strings.TrimSpace(in.TG.ChatID)
		if !reBotTok.MatchString(t) || !reChat.MatchString(c) {
			return "invalid Telegram bot token or chat id"
		}
		l.TG = &LinkTG{Enabled: true, Token: t, ChatID: c}
	} else if in.TG != nil {
		l.TG = &LinkTG{Enabled: false}
		if old != nil {
			l.TG.Token, l.TG.ChatID = old.Token, old.ChatID
		}
	}
	return ""
}

func hLinkCreate(w http.ResponseWriter, r *http.Request) {
	var in linkIn
	if !readJSON(w, r, &in) {
		return
	}
	now := nowMs()
	l := Link{ID: newID(), Active: true, Direct: true, Created: now, Updated: now, CreatedBy: adminUser(r)}
	if msg := applyLink(&l, in, nil); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	custom := strings.ToLower(strings.TrimSpace(in.Code))
	if custom != "" && (!reCode.MatchString(custom) || reservedCodes[custom]) {
		writeErr(w, 400, "custom code must be 4-12 letters/digits and not reserved")
		return
	}
	for try := 0; try < 25; try++ {
		code := custom
		if code == "" {
			n := 5
			if try > 8 {
				n = 6
			}
			code = randCode(n)
			if reservedCodes[code] {
				continue
			}
		}
		ok, err := fb.PutIfAbsent("link_codes/"+code, l.ID)
		if err != nil {
			writeErr(w, 500, "database error")
			return
		}
		if ok {
			l.Code = code
			break
		}
		if custom != "" {
			writeErr(w, 409, "that code is already taken")
			return
		}
	}
	if l.Code == "" {
		writeErr(w, 500, "could not allocate a short code")
		return
	}
	if err := fb.Put("links/"+l.ID, l); err != nil {
		writeErr(w, 500, "database error")
		return
	}
	logEv("link_create", nil, clientIP(r), "", r.UserAgent(), map[string]any{"link": l.ID, "code": l.Code, "by": l.CreatedBy, "dest": l.Dest})
	writeJSON(w, 200, map[string]any{"ok": true, "link": linkOut(l)})
}

func hLinkUpdate(w http.ResponseWriter, r *http.Request) {
	var in linkIn
	if !readJSON(w, r, &in) {
		return
	}
	var l Link
	if err := fb.Get("links/"+r.PathValue("id"), nil, &l); err != nil || l.ID == "" {
		writeErr(w, 404, "link not found")
		return
	}
	var old *LinkTG
	if l.TG != nil {
		c := *l.TG
		old = &c
	}
	if msg := applyLink(&l, in, old); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	l.Updated = nowMs()
	if err := fb.Put("links/"+l.ID, l); err != nil {
		writeErr(w, 500, "database error")
		return
	}
	dropLinkCache(l.ID, l.Code)
	logEv("link_update", nil, clientIP(r), "", r.UserAgent(), map[string]any{"link": l.ID, "code": l.Code, "by": adminUser(r), "active": l.Active})
	writeJSON(w, 200, map[string]any{"ok": true, "link": linkOut(l)})
}

func hLinks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rows, next, err := pageQuery("links", "$key", "", "", q.Get("cursor"), limitParam(q))
	if err != nil {
		writeErr(w, 500, "database error")
		return
	}
	totals := map[string]map[string]int64{}
	fb.Get("link_totals", nil, &totals)
	var items []map[string]any
	for _, row := range rows {
		var l Link
		if json.Unmarshal(row.Raw, &l) != nil {
			continue
		}
		o := linkOut(l)
		o["stats"] = derive(totals[l.ID])
		items = append(items, o)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "items": items, "next": next})
}

func hLinkDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var l Link
	if err := fb.Get("links/"+id, nil, &l); err != nil || l.ID == "" {
		writeErr(w, 404, "link not found")
		return
	}
	from, to, all := resolveRange(r.URL.Query())
	tot := map[string]int64{}
	var series []map[string]any
	var bd map[string]map[string]int64
	today := dayOf(nowMs())
	sf, st := from, to
	if all {
		sf, st = dayAdd(today, -59), today
	}
	d := fetchDaily("stats/link/"+id+"/daily", sf, st)
	if all {
		fb.Get("link_totals/"+id, nil, &tot)
	} else {
		tot = sumDaily(d)
	}
	series = buildSeries(d, sf, st)
	bd = breakdown(tot)
	pages := pagesAgg("stats/link/"+id+"/pages", "stats/link/"+id+"/pages_total", from, to, all)
	live := 0
	S.mu.Lock()
	for _, s := range S.byID {
		if s.Link == id {
			live++
		}
	}
	S.mu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true, "link": linkOut(l), "from": from, "to": to, "all": all, "totals": derive(tot), "series": series, "breakdown": bd, "pages": pages, "live": live})
}

// ---------- pages / traffic ----------

type pageRow struct {
	Path string `json:"path"`
	Org  int64  `json:"org"`
	Sh   int64  `json:"sh"`
	UOrg int64  `json:"uorg"`
	USh  int64  `json:"ush"`
}

func pagesAgg(daily, total, from, to string, all bool) []pageRow {
	agg := map[string]map[string]int64{}
	if all {
		fb.Get(total, nil, &agg)
	} else {
		flushCounters()
		q := url.Values{}
		q.Set("orderBy", jq("$key"))
		q.Set("startAt", jq(from))
		q.Set("endAt", jq(to))
		var m map[string]map[string]map[string]int64
		if err := fb.Get(daily, q, &m); err == nil {
			for _, pg := range m {
				for pk, v := range pg {
					if agg[pk] == nil {
						agg[pk] = map[string]int64{}
					}
					for k, n := range v {
						agg[pk][k] += n
					}
				}
			}
		}
	}
	out := make([]pageRow, 0, len(agg))
	for pk, v := range agg {
		out = append(out, pageRow{keyToPath(pk), v["org"], v["sh"], v["uorg"], v["ush"]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Org+out[i].Sh > out[j].Org+out[j].Sh })
	return out
}

func hTraffic(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from, to, all := resolveRange(q)
	rows := pagesAgg("stats/pages", "stats/pages_total", from, to, all)
	typ, search := q.Get("type"), strings.ToLower(q.Get("q"))
	var f []pageRow
	for _, p := range rows {
		if search != "" && !strings.Contains(p.Path, search) {
			continue
		}
		if (typ == "org" && p.Org == 0) || (typ == "sh" && p.Sh == 0) {
			continue
		}
		f = append(f, p)
	}
	if typ == "org" {
		sort.Slice(f, func(i, j int) bool { return f[i].Org > f[j].Org })
	} else if typ == "sh" {
		sort.Slice(f, func(i, j int) bool { return f[i].Sh > f[j].Sh })
	}
	per, _ := strconv.Atoi(q.Get("per"))
	if per < 5 || per > 100 {
		per = 20
	}
	pg, _ := strconv.Atoi(q.Get("page"))
	if pg < 1 {
		pg = 1
	}
	st, en := (pg-1)*per, pg*per
	if st > len(f) {
		st = len(f)
	}
	if en > len(f) {
		en = len(f)
	}
	var to2, so int64
	for _, p := range f {
		to2 += p.Org
		so += p.Sh
	}
	writeJSON(w, 200, map[string]any{"ok": true, "items": f[st:en], "total": len(f), "page": pg, "per": per, "sum_org": to2, "sum_sh": so, "from": from, "to": to, "all": all})
}

func hTrafficSummary(w http.ResponseWriter, r *http.Request) {
	today := dayOf(nowMs())
	y := dayAdd(today, -1)
	d := fetchDaily("stats/daily", y, today)
	tot := map[string]int64{}
	fb.Get("stats/total", nil, &tot)
	pick := func(m map[string]int64) map[string]int64 {
		return map[string]int64{"uv_org": m["uv_org"], "hit_org": m["hit_org"], "uv_sh": m["uv_sh"], "hit_sh": m["hit_sh"]}
	}
	writeJSON(w, 200, map[string]any{"ok": true, "today": pick(d[today]), "yesterday": pick(d[y]), "all": pick(tot)})
}

// ---------- sessions / events / live ----------

func sessRow(s Sess) map[string]any {
	return map[string]any{"id": s.ID, "link": s.Link, "code": s.Code, "title": s.LTitle, "fp": trunc(s.FP, 12), "ip": s.IP, "cc": s.CC, "dev": s.Dev,
		"src": s.Src, "partner": s.Partner, "status": s.Status, "step": s.Step + 1, "pages": s.Pages, "created": s.Created, "started": s.Started,
		"finished": s.Finished, "redeemed": s.Redeemed > 0, "ip_mis": s.IPMis, "no_ts": s.NoTS}
}

func hSessions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	lim := limitParam(q)
	fk, tk := rangeKeys(q)
	link, status := q.Get("link"), q.Get("status")
	var rows []kv
	var next string
	var err error
	switch {
	case link != "":
		a, b := link+"|"+fk, link+"|~"
		if fk != "" {
			b = link + "|" + tk + "~"
		} else {
			a = link + "|"
		}
		rows, next, err = pageQuery("sessions", "k_link", a, b, q.Get("cursor"), lim)
	case status != "":
		a, b := status+"|", status+"|~"
		if fk != "" {
			a, b = status+"|"+fk, status+"|"+tk+"~"
		}
		rows, next, err = pageQuery("sessions", "k_status", a, b, q.Get("cursor"), lim)
	default:
		b := ""
		if tk != "" {
			b = tk + "z"
		}
		rows, next, err = pageQuery("sessions", "$key", fk, b, q.Get("cursor"), lim)
	}
	if err != nil {
		writeErr(w, 500, "database error")
		return
	}
	items := []map[string]any{}
	for _, row := range rows {
		var s Sess
		if json.Unmarshal(row.Raw, &s) != nil {
			continue
		}
		if link != "" && status != "" && s.Status != status {
			continue
		}
		items = append(items, sessRow(s))
	}
	writeJSON(w, 200, map[string]any{"ok": true, "items": items, "next": next})
}

func hSessionDetail(w http.ResponseWriter, r *http.Request) {
	s := loadSession(r.PathValue("id"))
	if s == nil {
		writeErr(w, 404, "session not found")
		return
	}
	ev, _ := fb.Equal("events", "sid", s.ID)
	sort.Slice(ev, func(i, j int) bool { return ev[i].Key < ev[j].Key })
	var evs []json.RawMessage
	for _, e := range ev {
		evs = append(evs, e.Raw)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "session": s, "events": evs})
}

func hEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	lim := limitParam(q)
	fk, tk := rangeKeys(q)
	var rows []kv
	var next string
	var err error
	if ty := q.Get("type"); ty != "" {
		a, b := ty+"|", ty+"|~"
		if fk != "" {
			a, b = ty+"|"+fk, ty+"|"+tk+"~"
		}
		rows, next, err = pageQuery("events", "k_ty", a, b, q.Get("cursor"), lim)
	} else if link := q.Get("link"); link != "" {
		rows, next, err = pageQuery("events", "k_link", link+"|", link+"|~", q.Get("cursor"), lim)
	} else {
		b := ""
		if tk != "" {
			b = tk + "z"
		}
		rows, next, err = pageQuery("events", "$key", fk, b, q.Get("cursor"), lim)
	}
	if err != nil {
		writeErr(w, 500, "database error")
		return
	}
	items := []json.RawMessage{}
	for _, row := range rows {
		items = append(items, row.Raw)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "items": items, "next": next})
}

func hLogins(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rows, next, err := pageQuery("login_attempts", "$key", "", "", q.Get("cursor"), limitParam(q))
	if err != nil {
		writeErr(w, 500, "database error")
		return
	}
	items := []json.RawMessage{}
	for _, row := range rows {
		items = append(items, row.Raw)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "items": items, "next": next})
}

func hLive(w http.ResponseWriter, r *http.Request) {
	now := nowMs()
	S.mu.Lock()
	items := []map[string]any{}
	for _, s := range S.byID {
		o := sessRow(*s)
		o["expires_ms"] = s.eff() - now
		o["last_seen"] = s.LastSeen
		items = append(items, o)
	}
	S.mu.Unlock()
	sort.Slice(items, func(i, j int) bool { return items[i]["created"].(int64) > items[j]["created"].(int64) })
	if len(items) > 200 {
		items = items[:200]
	}
	writeJSON(w, 200, map[string]any{"ok": true, "items": items})
}

func hExport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	fk, tk := rangeKeys(q)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="sessions.csv"`)
	cw := csv.NewWriter(w)
	cw.Write([]string{"id", "created", "link_code", "title", "status", "step", "pages", "src", "partner", "ip", "country", "device", "fingerprint", "started", "finished", "took_sec", "redeemed", "ip_mismatch"})
	cursor := ""
	link := q.Get("link")
	for page := 0; page < 40; page++ {
		var rows []kv
		var next string
		var err error
		if link != "" {
			a, b := link+"|", link+"|~"
			if fk != "" {
				a, b = link+"|"+fk, link+"|"+tk+"~"
			}
			rows, next, err = pageQuery("sessions", "k_link", a, b, cursor, 250)
		} else {
			b := ""
			if tk != "" {
				b = tk + "z"
			}
			rows, next, err = pageQuery("sessions", "$key", fk, b, cursor, 250)
		}
		if err != nil {
			break
		}
		for _, row := range rows {
			var s Sess
			if json.Unmarshal(row.Raw, &s) != nil {
				continue
			}
			took := ""
			if s.Finished > 0 && s.Started > 0 {
				took = fmt.Sprint((s.Finished - s.Started) / 1000)
			}
			cw.Write([]string{s.ID, time.UnixMilli(s.Created).In(loc).Format("2006-01-02 15:04:05"), s.Code, s.LTitle, s.Status, fmt.Sprint(s.Step + 1), fmt.Sprint(s.Pages), s.Src, s.Partner, s.IP, s.CC, s.Dev, s.FP,
				fmt.Sprint(s.Started), fmt.Sprint(s.Finished), took, fmt.Sprint(s.Redeemed > 0), fmt.Sprint(s.IPMis)})
		}
		if next == "" {
			break
		}
		cursor = next
	}
	cw.Flush()
}

// ---------- settings ----------

func hSettingsGet(w http.ResponseWriter, r *http.Request) {
	s := *getSettings()
	s.TurnstileSec = mask(s.TurnstileSec)
	bots := make([]TGBot, len(s.Bots))
	for i, b := range s.Bots {
		b.Token = mask(b.Token)
		bots[i] = b
	}
	s.Bots = bots
	writeJSON(w, 200, map[string]any{"ok": true, "settings": s, "turnstile_env": cfg.TurnstileSecret != ""})
}

func hSettingsPut(w http.ResponseWriter, r *http.Request) {
	var in Settings
	if !readJSON(w, r, &in) {
		return
	}
	old := getSettings()
	if in.SessionMin < 5 || in.SessionMin > 180 || in.GraceMin < 0 || in.GraceMin > 60 || in.DefPages < 1 || in.DefPages > 8 || in.DefMinSec < 0 || in.DefMinSec > 900 {
		writeErr(w, 400, "value out of range")
		return
	}
	if in.MaxOpenPerIP < 1 || in.MaxOpenPerIP > 500 {
		in.MaxOpenPerIP = 15
	}
	if in.SearchEngine != "google" && in.SearchEngine != "bing" && in.SearchEngine != "duckduckgo" {
		in.SearchEngine = "google"
	}
	in.SearchQuery = trunc(strings.TrimSpace(in.SearchQuery), 100)
	if in.SearchQuery == "" {
		writeErr(w, 400, "search query is required")
		return
	}
	in.SiteURL = strings.TrimRight(strings.TrimSpace(in.SiteURL), "/")
	if !validHTTPURL(in.SiteURL) {
		writeErr(w, 400, "site URL must be http(s)")
		return
	}
	var pages []string
	for _, p := range in.StepPages {
		p = strings.TrimSpace(p)
		if p != "" && len(pages) < 150 {
			pages = append(pages, normPath(p))
		}
	}
	if len(pages) == 0 {
		writeErr(w, 400, "add at least one step page")
		return
	}
	in.StepPages = pages
	if strings.HasPrefix(in.TurnstileSec, "••••") {
		in.TurnstileSec = old.TurnstileSec
	}
	if len(in.Bots) > 10 {
		writeErr(w, 400, "max 10 bots")
		return
	}
	oldTok := map[string]string{}
	for _, b := range old.Bots {
		oldTok[b.ID] = b.Token
	}
	for i := range in.Bots {
		b := &in.Bots[i]
		if b.ID == "" {
			b.ID = randHex(5)
		}
		if strings.HasPrefix(b.Token, "••••") {
			b.Token = oldTok[b.ID]
		}
		b.Name = trunc(b.Name, 40)
		if !reBotTok.MatchString(b.Token) {
			writeErr(w, 400, "bot \""+b.Name+"\": invalid token format")
			return
		}
		var ids []string
		for _, c := range b.ChatIDs {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			if !reChat.MatchString(c) {
				writeErr(w, 400, "invalid chat id: "+trunc(c, 30))
				return
			}
			ids = append(ids, c)
		}
		b.ChatIDs = ids
		var evs []string
		for _, e := range b.Events {
			if e == "start" || e == "arrive" || e == "complete" || e == "fail" {
				evs = append(evs, e)
			}
		}
		b.Events = evs
	}
	if err := saveSettings(&in); err != nil {
		writeErr(w, 500, "database error")
		return
	}
	logEv("settings_update", nil, clientIP(r), "", r.UserAgent(), map[string]any{"by": adminUser(r)})
	hSettingsGet(w, r)
}

func hTGTest(w http.ResponseWriter, r *http.Request) {
	var q struct {
		BotID  string `json:"bot_id"`
		Token  string `json:"token"`
		ChatID string `json:"chat_id"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	var pairs [][2]string
	if q.BotID != "" {
		for _, b := range getSettings().Bots {
			if b.ID == q.BotID {
				for _, c := range b.ChatIDs {
					pairs = append(pairs, [2]string{b.Token, c})
				}
			}
		}
	} else if reBotTok.MatchString(q.Token) && reChat.MatchString(q.ChatID) {
		pairs = append(pairs, [2]string{q.Token, q.ChatID})
	}
	if len(pairs) == 0 {
		writeErr(w, 400, "nothing to test (save the bot first, or enter token + chat id)")
		return
	}
	var res []string
	for _, p := range pairs {
		code, body, err := tgSend(p[0], p[1], "✅ <b>Dekho Hatke shortener</b>: test message")
		switch {
		case err != nil:
			res = append(res, p[1]+": network error")
		case code == 200:
			res = append(res, p[1]+": sent")
		default:
			res = append(res, fmt.Sprintf("%s: error %d %s", p[1], code, trunc(body, 120)))
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true, "results": res})
}

// ---------- API keys / admins / blocks ----------

func hKeys(w http.ResponseWriter, r *http.Request) {
	var m map[string]APIKey
	fb.Get("apikeys", nil, &m)
	items := []APIKey{}
	for _, k := range m {
		k.Hash = ""
		items = append(items, k)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Created > items[j].Created })
	writeJSON(w, 200, map[string]any{"ok": true, "items": items})
}

func hKeyCreate(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	name := trunc(strings.TrimSpace(q.Name), 40)
	if name == "" {
		writeErr(w, 400, "name required")
		return
	}
	raw := "dhk_" + randToken(24)
	k := APIKey{ID: newID(), Name: name, Hash: sha(raw), Prefix: raw[:8], Active: true, Created: nowMs()}
	if err := fb.Put("apikeys/"+k.ID, k); err != nil {
		writeErr(w, 500, "database error")
		return
	}
	dropAPIKeyCache()
	logEv("apikey_create", nil, clientIP(r), "", r.UserAgent(), map[string]any{"name": name, "by": adminUser(r)})
	writeJSON(w, 200, map[string]any{"ok": true, "key": raw, "id": k.ID})
}

func hKeyRevoke(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Active bool `json:"active"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	id := r.PathValue("id")
	if err := fb.Patch("apikeys/"+id, map[string]any{"active": q.Active}); err != nil {
		writeErr(w, 500, "database error")
		return
	}
	dropAPIKeyCache()
	logEv("apikey_toggle", nil, clientIP(r), "", r.UserAgent(), map[string]any{"id": id, "active": q.Active, "by": adminUser(r)})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func hAdmins(w http.ResponseWriter, r *http.Request) {
	var m map[string]Admin
	fb.Get("admins", nil, &m)
	items := []Admin{}
	for _, a := range m {
		a.Hash = ""
		items = append(items, a)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Username < items[j].Username })
	writeJSON(w, 200, map[string]any{"ok": true, "items": items, "me": adminUser(r)})
}

func hAdminCreate(w http.ResponseWriter, r *http.Request) {
	var q struct{ Username, Password string }
	var raw struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &raw) {
		return
	}
	q.Username, q.Password = strings.ToLower(strings.TrimSpace(raw.Username)), raw.Password
	if !reUser.MatchString(q.Username) || len(q.Password) < 10 {
		writeErr(w, 400, "username 3-32 chars (a-z 0-9 _ . -), password at least 10 characters")
		return
	}
	ok, err := fb.PutIfAbsent("admins/"+q.Username, Admin{Username: q.Username, Hash: hashPassword(q.Password), Created: nowMs()})
	if err != nil || !ok {
		writeErr(w, 409, "username exists or database error")
		return
	}
	logEv("admin_create", nil, clientIP(r), "", r.UserAgent(), map[string]any{"user": q.Username, "by": adminUser(r)})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func hAdminPassword(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	u := r.PathValue("u")
	if !reUser.MatchString(u) || len(q.Password) < 10 {
		writeErr(w, 400, "password must be at least 10 characters")
		return
	}
	if err := fb.Patch("admins/"+u, map[string]any{"hash": hashPassword(q.Password)}); err != nil {
		writeErr(w, 500, "database error")
		return
	}
	logEv("admin_password", nil, clientIP(r), "", r.UserAgent(), map[string]any{"user": u, "by": adminUser(r)})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func hAdminDisable(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Disabled bool `json:"disabled"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	u := r.PathValue("u")
	if u == adminUser(r) && q.Disabled {
		writeErr(w, 400, "you cannot disable your own account")
		return
	}
	if err := fb.Patch("admins/"+u, map[string]any{"disabled": q.Disabled}); err != nil {
		writeErr(w, 500, "database error")
		return
	}
	acMu.Lock()
	acache = map[string]acEnt{}
	acMu.Unlock()
	logEv("admin_disable", nil, clientIP(r), "", r.UserAgent(), map[string]any{"user": u, "disabled": q.Disabled, "by": adminUser(r)})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func hBlocks(w http.ResponseWriter, r *http.Request) {
	var m map[string]map[string]any
	fb.Get("blocks", nil, &m)
	items := []map[string]any{}
	for id, b := range m {
		b["id"] = id
		items = append(items, b)
	}
	sort.Slice(items, func(i, j int) bool { return fmt.Sprint(items[i]["created"]) > fmt.Sprint(items[j]["created"]) })
	writeJSON(w, 200, map[string]any{"ok": true, "items": items})
}

func hBlockAdd(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Type   string `json:"type"`
		Value  string `json:"value"`
		Reason string `json:"reason"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	q.Value = strings.ToLower(strings.TrimSpace(q.Value))
	if (q.Type == "ip" && !isIP(q.Value)) || (q.Type == "fp" && cleanFP(q.Value) == "") || (q.Type != "ip" && q.Type != "fp") {
		writeErr(w, 400, "enter a valid IP address or fingerprint")
		return
	}
	id := q.Type + "_" + sha(q.Value)[:16]
	if err := fb.Put("blocks/"+id, map[string]any{"type": q.Type, "value": q.Value, "reason": trunc(q.Reason, 120), "active": true, "created": nowMs(), "by": adminUser(r)}); err != nil {
		writeErr(w, 500, "database error")
		return
	}
	loadBlocks()
	logEv("block_add", nil, clientIP(r), "", r.UserAgent(), map[string]any{"type": q.Type, "value": q.Value, "by": adminUser(r)})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func hBlockToggle(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Active bool `json:"active"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	id := r.PathValue("id")
	if err := fb.Patch("blocks/"+id, map[string]any{"active": q.Active}); err != nil {
		writeErr(w, 500, "database error")
		return
	}
	loadBlocks()
	logEv("block_toggle", nil, clientIP(r), "", r.UserAgent(), map[string]any{"id": id, "active": q.Active, "by": adminUser(r)})
	writeJSON(w, 200, map[string]any{"ok": true})
}
