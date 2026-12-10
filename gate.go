package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

type gateReq struct {
	FP    string `json:"fp"`
	FPX   string `json:"fpx"`
	Path  string `json:"path"`
	Ref   string `json:"ref"`
	Step  int    `json:"step"`
	Token string `json:"token"`
	Code  string `json:"code"`
}

func closeAll(ex []Sess) {
	for _, c := range ex {
		afterClose(c)
	}
}

func maxI(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func sessionResp(c Sess, l *Link, existing bool) map[string]any {
	st := getSettings()
	q := st.SearchQuery
	if l != nil && l.Query != "" {
		q = l.Query
	}
	return map[string]any{
		"ok": true, "session_id": c.ID, "status": c.Status, "existing": existing,
		"search_query": q, "search_url": searchURL(st.SearchEngine, q), "site_url": st.SiteURL,
		"pages": c.Pages, "created": c.Created, "expires_at": c.Deadline, "expires_in_ms": c.eff() - nowMs(),
		"grace_ms": c.GraceMs,
	}
}

// ---------- browser: gate state (called on every page view) ----------

func hGateState(w http.ResponseWriter, r *http.Request) {
	var q gateReq
	if !readJSON(w, r, &q) {
		return
	}
	fp := cleanFP(q.FP)
	if fp == "" {
		writeErr(w, 400, "bad fingerprint")
		return
	}
	ip, ua := clientIP(r), r.UserAgent()
	path := normPath(q.Path)
	now := nowMs()
	if isBlocked(ip, fp) {
		writeJSON(w, 200, map[string]any{"ok": true, "mode": "none"})
		return
	}
	st := getSettings()

	S.mu.Lock()
	s, expired := S.activeFor(fp, now)
	mismatch := false
	if s != nil && st.StrictIP && s.IP != "" && s.IP != ip {
		mismatch = true
		s = nil
	}
	var resp map[string]any
	var snap Sess
	var arrived, changed, match bool
	if s != nil {
		if s.IP != "" && s.IP != ip && !s.IPMis {
			s.IPMis = true
			changed = true
		}
		if s.Status == "pending" {
			s.Status = "active"
			s.Started = now
			s.Step = 0
			s.StepIn = now
			s.IP2 = ip
			s.UA2 = trunc(ua, 300)
			s.keys()
			arrived, changed = true, true
		}
		s.LastSeen = now
		s.Views++
		exp := ""
		if s.Step == 0 {
			if s.Steps[0] == "" {
				s.Steps[0] = path
				changed = true
			}
			match = true
		} else {
			exp = s.Steps[s.Step]
			match = path == exp
		}
		if match && s.StepIn == 0 {
			s.StepIn = now
			changed = true
		}
		rem := s.PerMs
		if s.StepIn > 0 {
			rem = s.StepIn + s.PerMs - now
		}
		if rem < 0 {
			rem = 0
		}
		last := s.Step == s.Pages-1
		resp = map[string]any{"ok": true, "mode": "gate", "sid": s.ID, "step": s.Step + 1, "total": s.Pages,
			"remaining_ms": rem, "last": last, "expires_ms": s.eff() - now, "src": s.Src, "title": s.LTitle}
		if !match {
			resp["mode"] = "goto"
			resp["path"] = exp
		} else if !last {
			resp["next"] = s.Steps[s.Step+1]
		} else {
			resp["ts_site"] = st.TurnstileSite
			resp["min_left_ms"] = maxI(0, s.Started+s.MinMs-now)
		}
		snap = s.clone()
	}
	S.mu.Unlock()
	closeAll(expired)

	if mismatch {
		logEv("gate_ip_mismatch", nil, ip, fp, ua, map[string]any{"path": path})
	}
	if resp == nil {
		recordHit(now, "org", path, fp, "")
		writeJSON(w, 200, map[string]any{"ok": true, "mode": "none", "expired": len(expired) > 0})
		return
	}
	recordHit(now, "sh", path, fp, snap.Link)
	if arrived {
		cd := dayOf(snap.Created)
		incG(cd, "started", 1)
		incL(snap.Link, cd, "started", 1)
		logEv("sess_arrive", &snap, ip, fp, ua, map[string]any{"path": path, "ref": trunc(q.Ref, 200), "ip_match": snap.IP == ip})
		go notify("arrive", snap, getLink(snap.Link))
	}
	if changed {
		persist(snap)
	}
	logEv("step_view", &snap, ip, fp, ua, map[string]any{"path": path, "step": snap.Step + 1, "match": match, "views": snap.Views})
	writeJSON(w, 200, resp)
}

// ---------- browser: advance to next step ----------

func hGateAdvance(w http.ResponseWriter, r *http.Request) {
	var q gateReq
	if !readJSON(w, r, &q) {
		return
	}
	fp := cleanFP(q.FP)
	if fp == "" {
		writeErr(w, 400, "bad fingerprint")
		return
	}
	ip, ua := clientIP(r), r.UserAgent()
	now := nowMs()
	S.mu.Lock()
	s, expired := S.activeFor(fp, now)
	if s == nil {
		S.mu.Unlock()
		closeAll(expired)
		writeErr(w, 410, "session expired or not found")
		return
	}
	if s.Status != "active" || q.Step != s.Step+1 || s.Step >= s.Pages-1 || s.StepIn == 0 {
		S.mu.Unlock()
		closeAll(expired)
		writeErr(w, 409, "step mismatch")
		return
	}
	if rem := s.StepIn + s.PerMs - now; rem > 0 {
		c := s.clone()
		S.mu.Unlock()
		closeAll(expired)
		logEv("step_early", &c, ip, fp, ua, map[string]any{"step": q.Step, "remaining_ms": rem})
		writeJSON(w, 425, map[string]any{"ok": false, "error": "wait", "remaining_ms": rem})
		return
	}
	s.Done = append(s.Done, StepRec{I: s.Step, Path: s.Steps[s.Step], In: s.StepIn, Out: now})
	s.Step++
	s.StepIn = 0
	s.LastSeen = now
	next := s.Steps[s.Step]
	c := s.clone()
	S.mu.Unlock()
	closeAll(expired)
	persist(c)
	logEv("step_advance", &c, ip, fp, ua, map[string]any{"to": c.Step + 1, "next": next})
	writeJSON(w, 200, map[string]any{"ok": true, "next": next})
}

// ---------- browser: final verification (Turnstile) + generate link ----------

func verifyTurnstile(secret, token, ip string) bool {
	if token == "" || len(token) > 2048 {
		return false
	}
	resp, err := tgHC.PostForm("https://challenges.cloudflare.com/turnstile/v0/siteverify",
		url.Values{"secret": {secret}, "response": {token}, "remoteip": {ip}})
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var out struct {
		Success bool `json:"success"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	return out.Success
}

func hGateFinish(w http.ResponseWriter, r *http.Request) {
	var q gateReq
	if !readJSON(w, r, &q) {
		return
	}
	fp := cleanFP(q.FP)
	if fp == "" {
		writeErr(w, 400, "bad fingerprint")
		return
	}
	ip, ua := clientIP(r), r.UserAgent()
	now := nowMs()
	S.mu.Lock()
	s, expired := S.activeFor(fp, now)
	if s == nil {
		S.mu.Unlock()
		closeAll(expired)
		writeErr(w, 410, "session expired or not found")
		return
	}
	if s.Status != "active" || s.Step != s.Pages-1 || s.StepIn == 0 || s.busy {
		S.mu.Unlock()
		closeAll(expired)
		writeErr(w, 409, "finish the previous steps first")
		return
	}
	wait := maxI(s.StepIn+s.PerMs-now, s.Started+s.MinMs-now)
	if wait > 0 {
		c := s.clone()
		S.mu.Unlock()
		closeAll(expired)
		logEv("finish_early", &c, ip, fp, ua, map[string]any{"remaining_ms": wait})
		writeJSON(w, 425, map[string]any{"ok": false, "error": "wait", "remaining_ms": wait})
		return
	}
	s.busy = true
	S.mu.Unlock()
	closeAll(expired)

	st := getSettings()
	noTS := st.TurnstileSec == ""
	if !noTS && !verifyTurnstile(st.TurnstileSec, q.Token, ip) {
		S.mu.Lock()
		s.busy = false
		c := s.clone()
		S.mu.Unlock()
		logEv("finish_captcha_fail", &c, ip, fp, ua, nil)
		writeErr(w, 403, "captcha verification failed")
		return
	}
	S.mu.Lock()
	if s.Open == 0 {
		S.mu.Unlock()
		writeErr(w, 409, "session closed")
		return
	}
	s.NoTS = noTS
	s.Done = append(s.Done, StepRec{I: s.Step, Path: s.Steps[s.Step], In: s.StepIn, Out: now})
	c := S.closeLocked(s, "completed", now)
	S.mu.Unlock()
	afterClose(c)

	resp := map[string]any{"ok": true, "src": c.Src, "sid": c.ID}
	if c.Src == "direct" {
		l := getLink(c.Link)
		if l == nil || l.Dest == "" {
			writeErr(w, 500, "link unavailable")
			return
		}
		S.mu.Lock()
		s.Redeemed = now
		S.mu.Unlock()
		enqPatch("sessions/"+c.ID, map[string]any{"redeemed": now})
		incG(dayOf(c.Created), "redeemed", 1)
		logEv("redeem_direct", &c, ip, fp, ua, nil)
		resp["dest"] = l.Dest
	} else {
		resp["return"] = c.Ret
		resp["fp"] = c.FP
	}
	writeJSON(w, 200, resp)
}

// ---------- browser: direct short link start ----------

var startLim = NewLimiter()

func hPublicLink(w http.ResponseWriter, r *http.Request) {
	l := getLinkByCode(strings.ToLower(r.URL.Query().Get("code")))
	if l == nil || !l.Active || !l.Direct {
		writeErr(w, 404, "link not available")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "title": l.Title, "pages": l.Pages})
}

func hPublicStart(w http.ResponseWriter, r *http.Request) {
	var q gateReq
	if !readJSON(w, r, &q) {
		return
	}
	ip := clientIP(r)
	if !startLim.Allow("start:"+ip, 0.1, 6) {
		writeErr(w, 429, "too many attempts, try again in a minute")
		return
	}
	fp := cleanFP(q.FP)
	l := getLinkByCode(strings.ToLower(q.Code))
	if fp == "" || l == nil || !l.Active || !l.Direct {
		writeErr(w, 404, "link not available")
		return
	}
	if isBlocked(ip, fp) {
		writeErr(w, 403, "blocked")
		return
	}
	c, existing, msg := createSession(l, fp, q.FPX, ip, r.UserAgent(), clientCC(r), "direct", "", "", "")
	if msg != "" {
		writeErr(w, 429, msg)
		return
	}
	writeJSON(w, 200, sessionResp(c, l, existing))
}

// ---------- partner (server-to-server) API ----------

var apiLim = NewLimiter()

func apiAuth(w http.ResponseWriter, r *http.Request) *APIKey {
	raw := r.Header.Get("X-API-Key")
	if raw == "" || len(raw) > 100 {
		writeErr(w, 401, "missing API key")
		return nil
	}
	k := apiKeyLookup(raw)
	if k == nil {
		logEv("api_auth_fail", nil, clientIP(r), "", r.UserAgent(), nil)
		writeErr(w, 401, "invalid API key")
		return nil
	}
	if !apiLim.Allow("k:"+k.ID, 20, 60) {
		writeErr(w, 429, "rate limited")
		return nil
	}
	return k
}

func hAPICreate(w http.ResponseWriter, r *http.Request) {
	k := apiAuth(w, r)
	if k == nil {
		return
	}
	var q struct {
		Code, Fingerprint, FPX, IP, UA, Country, ReturnURL, Ref string
	}
	var raw struct {
		Code        string `json:"code"`
		Fingerprint string `json:"fingerprint"`
		FPX         string `json:"fpx"`
		IP          string `json:"ip"`
		UA          string `json:"user_agent"`
		Country     string `json:"country"`
		ReturnURL   string `json:"return_url"`
		Ref         string `json:"ref"`
	}
	if !readJSON(w, r, &raw) {
		return
	}
	q.Code, q.Fingerprint, q.FPX, q.IP, q.UA, q.Country, q.ReturnURL, q.Ref = raw.Code, raw.Fingerprint, raw.FPX, raw.IP, raw.UA, raw.Country, raw.ReturnURL, raw.Ref
	fp := cleanFP(q.Fingerprint)
	l := getLinkByCode(strings.ToLower(q.Code))
	if fp == "" {
		writeErr(w, 400, "fingerprint must be 32-64 hex chars")
		return
	}
	if l == nil || !l.Active {
		writeErr(w, 404, "link not found or disabled")
		return
	}
	ip := q.IP
	if !isIP(ip) {
		ip = clientIP(r)
	}
	if isBlocked(ip, fp) {
		writeErr(w, 403, "blocked")
		return
	}
	ua := q.UA
	if ua == "" {
		ua = "unknown"
	}
	if q.ReturnURL != "" && !validHTTPURL(q.ReturnURL) {
		writeErr(w, 400, "return_url must be http(s)")
		return
	}
	enqPatch("apikeys/"+k.ID, map[string]any{"last_used": nowMs()})
	c, existing, msg := createSession(l, fp, q.FPX, ip, ua, strings.ToUpper(trunc(q.Country, 2)), "api", k.Name, q.ReturnURL, q.Ref)
	if msg != "" {
		writeErr(w, 429, msg)
		return
	}
	writeJSON(w, 200, sessionResp(c, l, existing))
}

func hAPIGet(w http.ResponseWriter, r *http.Request) {
	if apiAuth(w, r) == nil {
		return
	}
	s := loadSession(r.PathValue("id"))
	if s == nil {
		writeErr(w, 404, "session not found")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "session_id": s.ID, "status": s.Status, "step": s.Step + 1, "pages": s.Pages,
		"completed": s.Status == "completed", "redeemed": s.Redeemed > 0, "expires_in_ms": maxI(0, s.eff()-nowMs())})
}

var (
	redeemMu sync.Mutex
	redeemed = map[string]bool{}
)

func hAPIVerify(w http.ResponseWriter, r *http.Request) {
	if apiAuth(w, r) == nil {
		return
	}
	var q struct {
		Fingerprint string `json:"fingerprint"`
		Consume     *bool  `json:"consume"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	s := loadSession(r.PathValue("id"))
	if s == nil {
		writeErr(w, 404, "session not found")
		return
	}
	bad := func(reason string) {
		logEv("verify_fail", s, clientIP(r), cleanFP(q.Fingerprint), r.UserAgent(), map[string]any{"reason": reason})
		writeJSON(w, 200, map[string]any{"ok": true, "valid": false, "reason": reason, "status": s.Status})
	}
	if cleanFP(q.Fingerprint) != s.FP {
		bad("fingerprint_mismatch")
		return
	}
	if s.Status != "completed" {
		bad("not_completed")
		return
	}
	l := getLink(s.Link)
	if l == nil {
		bad("link_missing")
		return
	}
	consume := q.Consume == nil || *q.Consume
	if consume {
		redeemMu.Lock()
		if redeemed[s.ID] || s.Redeemed > 0 {
			redeemMu.Unlock()
			bad("already_redeemed")
			return
		}
		redeemed[s.ID] = true
		if len(redeemed) > 20000 {
			redeemed = map[string]bool{s.ID: true}
		}
		redeemMu.Unlock()
		now := nowMs()
		S.mu.Lock()
		if m, ok := S.recent[s.ID]; ok {
			m.Redeemed = now
		}
		S.mu.Unlock()
		enqPatch("sessions/"+s.ID, map[string]any{"redeemed": now})
		incG(dayOf(s.Created), "redeemed", 1)
		logEv("redeem_api", s, clientIP(r), s.FP, r.UserAgent(), map[string]any{"partner": s.Partner})
	}
	writeJSON(w, 200, map[string]any{"ok": true, "valid": true, "session_id": s.ID, "destination": l.Dest, "fingerprint": s.FP,
		"link": map[string]any{"code": l.Code, "title": l.Title}, "completed_at": s.Finished, "elapsed_ms": s.Finished - s.Started,
		"ip": s.IP, "consumed": consume})
}
