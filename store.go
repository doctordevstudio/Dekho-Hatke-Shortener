package main

import (
	"encoding/json"
	"log"
	"math/rand"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ---------------- models ----------------

type TGBot struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Token   string   `json:"token"`
	ChatIDs []string `json:"chat_ids"`
	Events  []string `json:"events"` // start, arrive, complete, fail
	Active  bool     `json:"active"`
}

type Settings struct {
	SessionMin     int      `json:"session_min"`
	GraceMin       int      `json:"grace_min"`
	DefPages       int      `json:"def_pages"`
	DefMinSec      int      `json:"def_min_sec"`
	SearchQuery    string   `json:"search_query"`
	SearchEngine   string   `json:"search_engine"`
	SiteURL        string   `json:"site_url"`
	StepPages      []string `json:"step_pages"`
	TurnstileSite  string   `json:"turnstile_site"`
	TurnstileSec   string   `json:"turnstile_secret"`
	StrictIP       bool     `json:"strict_ip"`
	MaxOpenPerIP   int      `json:"max_open_per_ip"`
	Bots           []TGBot  `json:"bots"`
	UpdatedAt      int64    `json:"updated_at"`
}

type LinkTG struct {
	Enabled bool   `json:"enabled"`
	Token   string `json:"token"`
	ChatID  string `json:"chat_id"`
}

type Link struct {
	ID        string  `json:"id"`
	Code      string  `json:"code"`
	Title     string  `json:"title"`
	Dest      string  `json:"dest"`
	Pages     int     `json:"pages"`
	MinSec    int     `json:"min_sec"`
	Active    bool    `json:"active"`
	Direct    bool    `json:"direct"` // short URL opens the gate directly on the website
	Query     string  `json:"query,omitempty"`
	TG        *LinkTG `json:"tg,omitempty"`
	Note      string  `json:"note,omitempty"`
	CreatedBy string  `json:"created_by"`
	Created   int64   `json:"created"`
	Updated   int64   `json:"updated"`
}

type StepRec struct {
	I    int    `json:"i"`
	Path string `json:"p"`
	In   int64  `json:"in"`
	Out  int64  `json:"out"`
}

type Sess struct {
	ID       string    `json:"id"`
	Link     string    `json:"link"`
	Code     string    `json:"code"`
	LTitle   string    `json:"ltitle"`
	FP       string    `json:"fp"`
	FPX      string    `json:"fpx,omitempty"`
	IP       string    `json:"ip"`
	IP2      string    `json:"ip2,omitempty"`
	UA       string    `json:"ua"`
	UA2      string    `json:"ua2,omitempty"`
	CC       string    `json:"cc"`
	Dev      string    `json:"dev"`
	Src      string    `json:"src"` // direct | api
	Partner  string    `json:"partner,omitempty"`
	Ret      string    `json:"ret,omitempty"`
	Ref      string    `json:"ref,omitempty"`
	Created  int64     `json:"created"`
	Started  int64     `json:"started"`
	Deadline int64     `json:"deadline"`
	GraceMs  int64     `json:"grace_ms"`
	Status   string    `json:"status"` // pending | active | completed | failed
	Open     int       `json:"open"`
	Pages    int       `json:"pages"`
	Steps    []string  `json:"steps"`
	Step     int       `json:"step"`
	StepIn   int64     `json:"step_in"`
	PerMs    int64     `json:"per_ms"`
	MinMs    int64     `json:"min_ms"`
	Done     []StepRec `json:"done,omitempty"`
	LastSeen int64     `json:"last_seen"`
	Views    int       `json:"views"`
	Finished int64     `json:"finished"`
	Redeemed int64     `json:"redeemed"`
	IPMis    bool      `json:"ip_mis,omitempty"`
	NoTS     bool      `json:"no_ts,omitempty"`
	KLink    string    `json:"k_link"`
	KStatus  string    `json:"k_status"`
	KFP      string    `json:"k_fp"`
	busy     bool
}

func (s *Sess) clone() Sess {
	c := *s
	c.Steps = append([]string(nil), s.Steps...)
	c.Done = append([]StepRec(nil), s.Done...)
	return c
}

func (s *Sess) keys() {
	t := pad13(s.Created)
	s.KLink = s.Link + "|" + t + "|" + s.ID
	s.KStatus = s.Status + "|" + t + "|" + s.ID
	s.KFP = s.FP + "|" + t + "|" + s.ID
}

func (s *Sess) eff() int64 {
	d := s.Deadline
	if s.Started > 0 {
		d += s.GraceMs
	}
	return d
}

// ---------------- session store ----------------

type Store struct {
	mu      sync.Mutex
	byID    map[string]*Sess
	byFP    map[string][]*Sess
	recent  map[string]*Sess
	recentQ []string
}

var S = &Store{byID: map[string]*Sess{}, byFP: map[string][]*Sess{}, recent: map[string]*Sess{}}

func (st *Store) add(s *Sess) {
	st.byID[s.ID] = s
	st.byFP[s.FP] = append(st.byFP[s.FP], s)
}

func (st *Store) remove(s *Sess) {
	delete(st.byID, s.ID)
	l := st.byFP[s.FP]
	for i, x := range l {
		if x == s {
			l = append(l[:i], l[i+1:]...)
			break
		}
	}
	if len(l) == 0 {
		delete(st.byFP, s.FP)
	} else {
		st.byFP[s.FP] = l
	}
	st.recent[s.ID] = s
	st.recentQ = append(st.recentQ, s.ID)
	if len(st.recentQ) > 3000 {
		old := st.recentQ[:1000]
		for _, id := range old {
			delete(st.recent, id)
		}
		st.recentQ = append([]string(nil), st.recentQ[1000:]...)
	}
}

// closeLocked closes a session in memory (caller holds st.mu) and returns a snapshot for afterClose.
func (st *Store) closeLocked(s *Sess, status string, now int64) Sess {
	s.Status = status
	s.Open = 0
	if status == "completed" {
		s.Finished = now
	}
	s.keys()
	st.remove(s)
	return s.clone()
}

// activeFor returns the newest open session of a fingerprint; overdue ones are closed and returned in expired.
func (st *Store) activeFor(fp string, now int64) (*Sess, []Sess) {
	var best *Sess
	var expired []Sess
	for _, s := range append([]*Sess(nil), st.byFP[fp]...) {
		if now > s.eff() && !s.busy {
			expired = append(expired, st.closeLocked(s, "failed", now))
			continue
		}
		if best == nil || s.Created > best.Created {
			best = s
		}
	}
	return best, expired
}

func persist(c Sess) { enqPut("sessions/"+c.ID, c) }

// afterClose does the I/O that must happen once a session is closed.
func afterClose(c Sess) {
	persist(c)
	day := dayOf(c.Created)
	if c.Status == "completed" {
		incG(day, "completed", 1)
		incL(c.Link, day, "completed", 1)
		if c.Started > 0 && c.Finished >= c.Started {
			sec := (c.Finished - c.Started) / 1000
			incG(day, "sec_sum", sec)
			incG(day, "sec_n", 1)
			incL(c.Link, day, "sec_sum", sec)
			incL(c.Link, day, "sec_n", 1)
		}
		logEv("sess_complete", &c, c.IP, c.FP, c.UA, map[string]any{"took_ms": c.Finished - c.Started})
		go notify("complete", c, getLink(c.Link))
	} else {
		incG(day, "failed", 1)
		incL(c.Link, day, "failed", 1)
		if c.Started > 0 {
			incG(day, "fail_started", 1)
			incL(c.Link, day, "fail_started", 1)
		}
		logEv("sess_expire", &c, c.IP, c.FP, c.UA, map[string]any{"step": c.Step + 1, "arrived": c.Started > 0})
		go notify("fail", c, getLink(c.Link))
	}
}

func bootSessions() {
	rows, err := fb.EqualNum("sessions", "open", 1)
	if err != nil {
		log.Printf("boot: cannot load open sessions: %v", err)
		return
	}
	now := nowMs()
	n := 0
	for _, r := range rows {
		var s Sess
		if json.Unmarshal(r.Raw, &s) != nil || s.ID == "" {
			continue
		}
		S.mu.Lock()
		if now > s.eff() {
			c := S.closeLocked(&s, "failed", now)
			S.mu.Unlock()
			afterClose(c)
			continue
		}
		S.add(&s)
		S.mu.Unlock()
		n++
	}
	log.Printf("boot: %d open sessions restored", n)
}

func sweeper() {
	for range time.Tick(30 * time.Second) {
		now := nowMs()
		var exp []Sess
		S.mu.Lock()
		for _, s := range S.byID {
			if now > s.eff() && !s.busy {
				exp = append(exp, S.closeLocked(s, "failed", now))
			}
		}
		S.mu.Unlock()
		for _, c := range exp {
			afterClose(c)
		}
	}
}

// loadSession finds a session in memory/recent cache, else in Firebase.
func loadSession(id string) *Sess {
	if len(id) < 10 || len(id) > 40 || strings.ContainsAny(id, "./$#[]") {
		return nil
	}
	S.mu.Lock()
	if s, ok := S.byID[id]; ok {
		c := s.clone()
		S.mu.Unlock()
		return &c
	}
	if s, ok := S.recent[id]; ok {
		c := s.clone()
		S.mu.Unlock()
		return &c
	}
	S.mu.Unlock()
	var s Sess
	if err := fb.Get("sessions/"+id, nil, &s); err != nil || s.ID == "" {
		return nil
	}
	return &s
}

// ---------------- write queue (ordered, async) ----------------

type wop struct {
	method string
	path   string
	data   []byte
}

var wq = make(chan wop, 8192)

func enq(op wop) {
	select {
	case wq <- op:
	default:
		go func() { wq <- op }()
	}
}

func enqPut(path string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	enq(wop{"PUT", path, b})
}

func enqPatch(path string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	enq(wop{"PATCH", path, b})
}

func writer() {
	for op := range wq {
		for try := 0; try < 4; try++ {
			var err error
			if op.method == "PUT" {
				err = fb.PutRaw(op.path, op.data)
			} else {
				err = fb.PatchRaw(op.path, op.data)
			}
			if err == nil {
				break
			}
			log.Printf("write retry %d %s: %v", try+1, op.path, err)
			time.Sleep(time.Duration(try+1) * 700 * time.Millisecond)
		}
	}
}

// ---------------- counters (batched atomic increments) ----------------

var (
	cmu      sync.Mutex
	counters = map[string]int64{}
)

func inc(rel string, n int64) {
	if n == 0 {
		return
	}
	cmu.Lock()
	counters[rel] += n
	cmu.Unlock()
}

func incG(day, key string, n int64) {
	inc("daily/"+day+"/"+key, n)
	inc("total/"+key, n)
}

func incL(lid, day, key string, n int64) {
	if lid == "" {
		return
	}
	inc("link/"+lid+"/daily/"+day+"/"+key, n)
	inc("@link_totals/"+lid+"/"+key, n)
}

func flushCounters() {
	cmu.Lock()
	cur := counters
	counters = map[string]int64{}
	cmu.Unlock()
	if len(cur) == 0 {
		return
	}
	chunk := map[string]any{}
	revert := map[string]string{}
	flush := func() {
		if len(chunk) == 0 {
			return
		}
		if err := fb.Patch("", chunk); err != nil {
			log.Printf("counter flush failed: %v", err)
			cmu.Lock()
			for pk := range chunk {
				counters[revert[pk]] += cur[revert[pk]]
			}
			cmu.Unlock()
		}
		chunk = map[string]any{}
		revert = map[string]string{}
	}
	for k, n := range cur {
		pk := "stats/" + k
		if strings.HasPrefix(k, "@") {
			pk = k[1:]
		}
		chunk[pk] = map[string]any{".sv": map[string]any{"increment": n}}
		revert[pk] = k
		if len(chunk) >= 250 {
			flush()
		}
	}
	flush()
}

func counterLoop() {
	for range time.Tick(4 * time.Second) {
		flushCounters()
	}
}

// ---------------- unique visitor tracking ----------------

type uvjob struct{ day, typ, fp, pk, lid string }

var (
	uvq    = make(chan uvjob, 4096)
	seenMu sync.Mutex
	seen   = map[string]struct{}{}
)

func firstSeen(k string) bool {
	seenMu.Lock()
	defer seenMu.Unlock()
	if _, ok := seen[k]; ok {
		return false
	}
	if len(seen) > 300000 {
		seen = map[string]struct{}{}
	}
	seen[k] = struct{}{}
	return true
}

func uvWorker() {
	for j := range uvq {
		if firstSeen("d|" + j.day + "|" + j.typ + "|" + j.fp) {
			if ok, err := fb.PutIfAbsent("uv/"+j.day+"/"+j.typ+"/"+j.fp, 1); err == nil && ok {
				inc("daily/"+j.day+"/uv_"+j.typ, 1)
			}
		}
		if firstSeen("a|" + j.typ + "|" + j.fp) {
			if ok, err := fb.PutIfAbsent("uvall/"+j.typ+"/"+j.fp, 1); err == nil && ok {
				inc("total/uv_"+j.typ, 1)
			}
		}
		if firstSeen("p|" + j.day + "|" + j.pk + "|" + j.typ + "|" + j.fp) {
			if ok, err := fb.PutIfAbsent("uvp/"+j.day+"/"+j.pk+"/"+j.typ+"/"+j.fp, 1); err == nil && ok {
				inc("pages/"+j.day+"/"+j.pk+"/u"+j.typ, 1)
				inc("pages_total/"+j.pk+"/u"+j.typ, 1)
			}
		}
		if j.lid != "" {
			if firstSeen("l|" + j.lid + "|" + j.day + "|" + j.fp) {
				if ok, err := fb.PutIfAbsent("uvl/"+j.lid+"/"+j.day+"/"+j.fp, 1); err == nil && ok {
					inc("link/"+j.lid+"/daily/"+j.day+"/uv_sh", 1)
				}
			}
			if firstSeen("la|" + j.lid + "|" + j.fp) {
				if ok, err := fb.PutIfAbsent("uvla/"+j.lid+"/"+j.fp, 1); err == nil && ok {
					inc("@link_totals/"+j.lid+"/uv_sh", 1)
				}
			}
		}
	}
}

var (
	pkMu   sync.Mutex
	pkSeen = map[string]bool{}
	okTop  = map[string]bool{"tools": true, "blog": true, "about": true, "contact": true, "privacy-policy": true, "terms": true, "disclaimer": true}
)

// canonKey bounds page-key cardinality so random URLs cannot bloat the database.
func canonKey(p string) string {
	segs := strings.Split(strings.Trim(normPath(p), "/"), "/")
	k := pageKey(p)
	if segs[0] != "" && !okTop[segs[0]] {
		if len(segs) == 1 {
			return "short-link"
		}
		return "other"
	}
	if len(segs) > 2 || len(k) > 70 {
		return "other"
	}
	pkMu.Lock()
	defer pkMu.Unlock()
	if !pkSeen[k] {
		if len(pkSeen) >= 400 {
			return "other"
		}
		pkSeen[k] = true
	}
	return k
}

// recordHit counts a page view. typ is "org" (organic) or "sh" (shortener traffic).
func recordHit(now int64, typ, path, fp, lid string) {
	day := dayOf(now)
	pk := canonKey(path)
	incG(day, "hit_"+typ, 1)
	incG(day, "hr_"+hourOf(now), 1)
	inc("pages/"+day+"/"+pk+"/"+typ, 1)
	inc("pages_total/"+pk+"/"+typ, 1)
	if lid != "" && typ == "sh" {
		incL(lid, day, "hit_sh", 1)
		inc("link/"+lid+"/pages/"+day+"/"+pk+"/sh", 1)
		inc("link/"+lid+"/pages_total/"+pk+"/sh", 1)
	}
	select {
	case uvq <- uvjob{day, typ, fp, pk, lid}:
	default:
	}
}

// ---------------- event log ----------------

func logEv(ty string, s *Sess, ip, fp, ua string, d map[string]any) {
	id := newID()
	t := nowMs()
	e := map[string]any{"t": t, "ty": ty, "ip": ip, "fp": fp, "ua": trunc(ua, 200), "d": d, "k_ty": ty + "|" + pad13(t) + "|" + id}
	if s != nil {
		e["sid"] = s.ID
		e["link"] = s.Link
		e["k_link"] = s.Link + "|" + pad13(t) + "|" + id
	}
	enqPut("events/"+id, e)
}

// ---------------- caches: settings, links, api keys, blocks ----------------

var (
	setMu  sync.Mutex
	setVal *Settings
	setAt  time.Time
)

func defaultSettings() *Settings {
	return &Settings{
		SessionMin: 20, GraceMin: 10, DefPages: 3, DefMinSec: 45,
		SearchQuery: "Dekho Hatke Finance Tools", SearchEngine: "google", SiteURL: "https://dekhohatke.com",
		MaxOpenPerIP: 15,
		StepPages: []string{
			"/blog/old-vs-new-tax-regime-fy-2026-27/", "/blog/how-home-loan-emi-works-reduce-interest/",
			"/blog/how-much-term-insurance-cover-do-you-need/", "/blog/sip-vs-lumpsum-vs-step-up-sip/",
			"/blog/stamp-duty-registration-charges-explained/", "/blog/nri-investing-and-loans-in-india-guide/",
			"/blog/improve-cibil-score-get-lower-loan-rates/", "/tools/home-loan-emi-calculator/",
			"/tools/income-tax-calculator-old-vs-new-regime/", "/tools/sip-calculator-step-up/",
			"/tools/term-insurance-calculator/", "/tools/ppf-calculator/",
		},
	}
}

func getSettings() *Settings {
	setMu.Lock()
	defer setMu.Unlock()
	if setVal != nil && time.Since(setAt) < 30*time.Second {
		return setVal
	}
	s := defaultSettings()
	var stored Settings
	if err := fb.Get("settings", nil, &stored); err == nil && stored.UpdatedAt > 0 {
		s = &stored
		d := defaultSettings()
		if s.SessionMin < 1 {
			s.SessionMin = d.SessionMin
		}
		if s.GraceMin < 0 {
			s.GraceMin = d.GraceMin
		}
		if s.DefPages < 1 {
			s.DefPages = d.DefPages
		}
		if s.DefMinSec < 0 {
			s.DefMinSec = d.DefMinSec
		}
		if s.SearchQuery == "" {
			s.SearchQuery = d.SearchQuery
		}
		if s.SearchEngine == "" {
			s.SearchEngine = d.SearchEngine
		}
		if s.SiteURL == "" {
			s.SiteURL = d.SiteURL
		}
		if s.MaxOpenPerIP < 1 {
			s.MaxOpenPerIP = d.MaxOpenPerIP
		}
		if len(s.StepPages) == 0 {
			s.StepPages = d.StepPages
		}
	} else if err != nil && setVal != nil {
		return setVal
	}
	if s.TurnstileSite == "" {
		s.TurnstileSite = cfg.TurnstileSite
	}
	if s.TurnstileSec == "" {
		s.TurnstileSec = cfg.TurnstileSecret
	}
	setVal, setAt = s, time.Now()
	return s
}

func saveSettings(s *Settings) error {
	s.UpdatedAt = nowMs()
	if err := fb.Put("settings", s); err != nil {
		return err
	}
	setMu.Lock()
	setVal, setAt = nil, time.Time{}
	setMu.Unlock()
	return nil
}

type linkEnt struct {
	l  *Link
	at time.Time
}

var (
	lcMu    sync.Mutex
	linkC   = map[string]linkEnt{}
	codeC   = map[string]struct {
		id string
		at time.Time
	}{}
)

func getLink(id string) *Link {
	if id == "" {
		return nil
	}
	lcMu.Lock()
	if e, ok := linkC[id]; ok && time.Since(e.at) < 60*time.Second {
		lcMu.Unlock()
		return e.l
	}
	lcMu.Unlock()
	var l Link
	if err := fb.Get("links/"+id, nil, &l); err != nil || l.ID == "" {
		return nil
	}
	lcMu.Lock()
	linkC[id] = linkEnt{&l, time.Now()}
	lcMu.Unlock()
	return &l
}

func getLinkByCode(code string) *Link {
	if !reCode.MatchString(code) {
		return nil
	}
	lcMu.Lock()
	if e, ok := codeC[code]; ok && time.Since(e.at) < 45*time.Second {
		lcMu.Unlock()
		if e.id == "" {
			return nil
		}
		return getLink(e.id)
	}
	lcMu.Unlock()
	var id string
	err := fb.Get("link_codes/"+code, nil, &id)
	if err != nil {
		return nil
	}
	lcMu.Lock()
	codeC[code] = struct {
		id string
		at time.Time
	}{id, time.Now()}
	lcMu.Unlock()
	if id == "" {
		return nil
	}
	return getLink(id)
}

func dropLinkCache(id, code string) {
	lcMu.Lock()
	delete(linkC, id)
	delete(codeC, code)
	lcMu.Unlock()
}

// API keys
type APIKey struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Hash     string `json:"hash"`
	Prefix   string `json:"prefix"`
	Active   bool   `json:"active"`
	Created  int64  `json:"created"`
	LastUsed int64  `json:"last_used"`
}

var (
	akMu  sync.Mutex
	akMap map[string]*APIKey
	akAt  time.Time
)

func apiKeyLookup(raw string) *APIKey {
	h := sha(raw)
	akMu.Lock()
	if akMap != nil && time.Since(akAt) < 60*time.Second {
		if k, ok := akMap[h]; ok {
			akMu.Unlock()
			return k
		}
	}
	akMu.Unlock()
	var m map[string]*APIKey
	if err := fb.Get("apikeys", nil, &m); err != nil {
		return nil
	}
	nm := map[string]*APIKey{}
	for _, k := range m {
		if k != nil && k.Active {
			nm[k.Hash] = k
		}
	}
	akMu.Lock()
	akMap, akAt = nm, time.Now()
	akMu.Unlock()
	return nm[h]
}

func dropAPIKeyCache() { akMu.Lock(); akMap = nil; akMu.Unlock() }

// blocks (IP / fingerprint deny list)
var (
	blMu sync.RWMutex
	blk  = map[string]bool{}
)

func isBlocked(ip, fp string) bool {
	blMu.RLock()
	defer blMu.RUnlock()
	return blk["ip:"+ip] || (fp != "" && blk["fp:"+fp])
}

func loadBlocks() {
	var m map[string]struct {
		Type   string `json:"type"`
		Value  string `json:"value"`
		Active bool   `json:"active"`
	}
	if err := fb.Get("blocks", nil, &m); err != nil {
		log.Printf("blocks load: %v", err)
		return
	}
	nb := map[string]bool{}
	for _, b := range m {
		if b.Active {
			nb[b.Type+":"+b.Value] = true
		}
	}
	blMu.Lock()
	blk = nb
	blMu.Unlock()
}

// ---------------- session creation ----------------

func pickSteps(n int, st *Settings) []string {
	steps := make([]string, n)
	pool := append([]string(nil), st.StepPages...)
	rand.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	for i := 1; i < n; i++ {
		if len(pool) == 0 {
			steps[i] = "/"
			continue
		}
		steps[i] = normPath(pool[(i-1)%len(pool)])
	}
	return steps
}

func searchURL(engine, q string) string {
	e := url.QueryEscape(q)
	switch engine {
	case "bing":
		return "https://www.bing.com/search?q=" + e
	case "duckduckgo":
		return "https://duckduckgo.com/?q=" + e
	}
	return "https://www.google.com/search?q=" + e
}

// createSession makes (or returns the existing open) session for a fingerprint+link.
func createSession(l *Link, fp, fpx, ip, ua, cc, src, partner, ret, ref string) (Sess, bool, string) {
	st := getSettings()
	now := nowMs()
	dev, _, _ := parseUA(ua)
	S.mu.Lock()
	var openIP int
	for _, x := range S.byID {
		if x.IP == ip {
			openIP++
		}
	}
	for _, x := range S.byFP[fp] {
		if x.Link == l.ID && now <= x.eff() && x.Status != "completed" {
			c := x.clone()
			S.mu.Unlock()
			return c, true, ""
		}
	}
	if openIP >= st.MaxOpenPerIP {
		S.mu.Unlock()
		return Sess{}, false, "too many open sessions from this network"
	}
	pages := l.Pages
	if pages < 1 {
		pages = 1
	}
	s := &Sess{
		ID: newID(), Link: l.ID, Code: l.Code, LTitle: l.Title, FP: fp, FPX: trunc(fpx, 240), IP: ip, UA: trunc(ua, 300), CC: cc, Dev: dev,
		Src: src, Partner: partner, Ret: trunc(ret, 500), Ref: trunc(ref, 120), Created: now,
		Deadline: now + int64(st.SessionMin)*60000, GraceMs: int64(st.GraceMin) * 60000,
		Status: "pending", Open: 1, Pages: pages, Steps: pickSteps(pages, st),
		MinMs: int64(l.MinSec) * 1000, LastSeen: now,
	}
	s.PerMs = (s.MinMs + int64(pages) - 1) / int64(pages)
	s.keys()
	S.add(s)
	c := s.clone()
	S.mu.Unlock()

	persist(c)
	day := dayOf(now)
	incG(day, "created", 1)
	incG(day, "src_"+src, 1)
	incG(day, "dev_"+dev, 1)
	if cc != "" {
		incG(day, "cc_"+rePK.ReplaceAllString(strings.ToLower(cc), ""), 1)
	}
	incL(l.ID, day, "created", 1)
	logEv("sess_create", &c, ip, fp, ua, map[string]any{"src": src, "partner": partner, "pages": pages, "min_sec": l.MinSec})
	go notify("start", c, l)
	return c, false, ""
}
