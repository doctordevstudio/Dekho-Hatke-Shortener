package main

import (
	"context"
	"embed"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"
)

//go:embed web/admin
var adminFS embed.FS

type Config struct {
	Port            string
	DBURL           string
	OriginSecret    string
	AdminUser       string
	AdminPass       string
	SiteURL         string
	Origins         []string
	TurnstileSite   string
	TurnstileSecret string
}

var (
	cfg     Config
	fb      *FB
	started = time.Now()
	gl      = NewLimiter()
)

func fatalf(f string, a ...any) { log.Fatalf(f, a...) }

func env(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

func loadServiceAccount() []byte {
	if v := os.Getenv("FIREBASE_SERVICE_ACCOUNT_JSON"); strings.TrimSpace(v) != "" {
		return []byte(v)
	}
	for _, p := range []string{os.Getenv("SERVICE_ACCOUNT_PATH"), "serviceAccount.json", "/etc/secrets/serviceAccount.json"} {
		if p == "" {
			continue
		}
		if b, err := os.ReadFile(p); err == nil {
			return b
		}
	}
	return nil
}

func protect(class string, perSec, burst float64, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !gl.Allow(class+":"+clientIP(r), perSec, burst) {
			w.Header().Set("Retry-After", "10")
			writeErr(w, 429, "too many requests")
			return
		}
		h(w, r)
	}
}

func adminStatic(w http.ResponseWriter, r *http.Request) {
	sub, _ := fs.Sub(adminFS, "web/admin")
	p := strings.TrimPrefix(r.URL.Path, "/admin/")
	if p == "" || !strings.Contains(p, ".") {
		p = "index.html"
	}
	b, err := fs.ReadFile(sub, p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := "text/html; charset=utf-8"
	switch {
	case strings.HasSuffix(p, ".js"):
		ct = "application/javascript; charset=utf-8"
	case strings.HasSuffix(p, ".css"):
		ct = "text/css; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	w.Write(b)
}

type root struct {
	mux *http.ServeMux
	sem chan struct{}
}

func (h root) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if e := recover(); e != nil {
			log.Printf("panic: %v", e)
			writeErr(w, 500, "internal error")
		}
	}()
	if r.URL.Path == "/health" || r.URL.Path == "/healthz" {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"ok": true, "uptime_s": int(time.Since(started).Seconds())})
		return
	}
	ip, cc := "", ""
	if cfg.OriginSecret != "" {
		// Origin lock: only Cloudflare (Worker / Transform Rule) knows the secret; direct *.onrender.com hits get 404.
		if !ctEq(r.Header.Get("X-DH-Origin"), cfg.OriginSecret) {
			http.NotFound(w, r)
			return
		}
		ip = r.Header.Get("X-DH-Client-IP")
		if !isIP(ip) {
			ip = r.Header.Get("CF-Connecting-IP")
		}
		cc = r.Header.Get("X-DH-Country")
		if cc == "" {
			cc = r.Header.Get("CF-IPCountry")
		}
	} else {
		ip = r.Header.Get("CF-Connecting-IP")
		if !isIP(ip) {
			ip = strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-For"), ",")[0])
		}
		cc = r.Header.Get("CF-IPCountry")
	}
	if !isIP(ip) {
		ip, _, _ = net.SplitHostPort(r.RemoteAddr)
	}
	cc = strings.ToUpper(trunc(cc, 2))
	if cc == "XX" || cc == "T1" {
		cc = ""
	}
	if isBlocked(ip, "") {
		writeErr(w, 403, "blocked")
		return
	}
	select {
	case h.sem <- struct{}{}:
		defer func() { <-h.sem }()
	default:
		w.Header().Set("Retry-After", "5")
		writeErr(w, 503, "busy")
		return
	}
	hd := w.Header()
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "no-referrer")
	hd.Set("X-Frame-Options", "DENY")
	if o := r.Header.Get("Origin"); o != "" {
		for _, a := range cfg.Origins {
			if o == a {
				hd.Set("Access-Control-Allow-Origin", o)
				hd.Set("Vary", "Origin")
				hd.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
				hd.Set("Access-Control-Allow-Headers", "Content-Type")
				hd.Set("Access-Control-Max-Age", "600")
			}
		}
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(204)
		return
	}
	h.mux.ServeHTTP(w, withCtx(r, ip, cc))
}

func main() {
	cfg = Config{
		Port: env("PORT", "8080"), DBURL: env("FIREBASE_DB_URL", ""), OriginSecret: env("ORIGIN_SECRET", ""),
		AdminUser: env("ADMIN_USERNAME", ""), AdminPass: os.Getenv("ADMIN_PASSWORD"), SiteURL: strings.TrimRight(env("SITE_URL", "https://dekhohatke.com"), "/"),
		TurnstileSite: env("TURNSTILE_SITE_KEY", ""), TurnstileSecret: env("TURNSTILE_SECRET_KEY", ""),
	}
	cfg.Origins = []string{cfg.SiteURL}
	for _, o := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimRight(strings.TrimSpace(o), "/"); o != "" {
			cfg.Origins = append(cfg.Origins, o)
		}
	}
	if l, err := time.LoadLocation(env("TZ", "Asia/Kolkata")); err == nil {
		loc = l
	}
	if cfg.DBURL == "" {
		fatalf("FIREBASE_DB_URL is required")
	}
	sa := loadServiceAccount()
	if sa == nil {
		fatalf("serviceAccount.json not found (put it next to the binary, or set FIREBASE_SERVICE_ACCOUNT_JSON)")
	}
	var err error
	if fb, err = newFB(cfg.DBURL, sa); err != nil {
		fatalf("firebase init: %v", err)
	}
	if _, err = fb.token(); err != nil {
		fatalf("firebase auth failed: %v", err)
	}
	if cfg.OriginSecret == "" {
		log.Printf("WARNING: ORIGIN_SECRET is empty - the origin is reachable directly. Set it in production.")
	}
	loadBlocks()
	ensureAdmin()
	go writer()
	go uvWorker()
	go tgWorker()
	go counterLoop()
	bootSessions()
	go sweeper()

	m := http.NewServeMux()
	m.HandleFunc("POST /api/v1/gate/state", protect("gs", 3, 20, hGateState))
	m.HandleFunc("POST /api/v1/gate/advance", protect("ga", 1, 10, hGateAdvance))
	m.HandleFunc("POST /api/v1/gate/finish", protect("gf", 0.5, 6, hGateFinish))
	m.HandleFunc("POST /api/v1/public/start", hPublicStart)
	m.HandleFunc("GET /api/v1/public/link", protect("pl", 2, 12, hPublicLink))
	m.HandleFunc("POST /api/v1/sessions", hAPICreate)
	m.HandleFunc("GET /api/v1/sessions/{id}", hAPIGet)
	m.HandleFunc("POST /api/v1/sessions/{id}/verify", hAPIVerify)

	m.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/admin/", http.StatusFound) })
	m.HandleFunc("GET /admin/", adminStatic)
	m.HandleFunc("POST /admin/api/login", protect("login", 0.2, 5, hLogin))
	m.HandleFunc("POST /admin/api/logout", hLogout)
	a := adminAuth
	m.HandleFunc("GET /admin/api/me", a(hMe))
	m.HandleFunc("GET /admin/api/dashboard", a(hDashboard))
	m.HandleFunc("GET /admin/api/links", a(hLinks))
	m.HandleFunc("POST /admin/api/links", a(hLinkCreate))
	m.HandleFunc("GET /admin/api/links/{id}", a(hLinkDetail))
	m.HandleFunc("PUT /admin/api/links/{id}", a(hLinkUpdate))
	m.HandleFunc("GET /admin/api/sessions", a(hSessions))
	m.HandleFunc("GET /admin/api/sessions/{id}", a(hSessionDetail))
	m.HandleFunc("GET /admin/api/events", a(hEvents))
	m.HandleFunc("GET /admin/api/logins", a(hLogins))
	m.HandleFunc("GET /admin/api/live", a(hLive))
	m.HandleFunc("GET /admin/api/traffic", a(hTraffic))
	m.HandleFunc("GET /admin/api/traffic/summary", a(hTrafficSummary))
	m.HandleFunc("GET /admin/api/export/sessions", a(hExport))
	m.HandleFunc("GET /admin/api/settings", a(hSettingsGet))
	m.HandleFunc("PUT /admin/api/settings", a(hSettingsPut))
	m.HandleFunc("POST /admin/api/telegram/test", a(hTGTest))
	m.HandleFunc("GET /admin/api/apikeys", a(hKeys))
	m.HandleFunc("POST /admin/api/apikeys", a(hKeyCreate))
	m.HandleFunc("POST /admin/api/apikeys/{id}/active", a(hKeyRevoke))
	m.HandleFunc("GET /admin/api/admins", a(hAdmins))
	m.HandleFunc("POST /admin/api/admins", a(hAdminCreate))
	m.HandleFunc("POST /admin/api/admins/{u}/password", a(hAdminPassword))
	m.HandleFunc("POST /admin/api/admins/{u}/disabled", a(hAdminDisable))
	m.HandleFunc("GET /admin/api/blocks", a(hBlocks))
	m.HandleFunc("POST /admin/api/blocks", a(hBlockAdd))
	m.HandleFunc("POST /admin/api/blocks/{id}/active", a(hBlockToggle))

	srv := &http.Server{
		Addr: ":" + cfg.Port, Handler: root{mux: m, sem: make(chan struct{}, 250)},
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 45 * time.Second,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	go func() {
		log.Printf("listening on :%s (tz %s)", cfg.Port, loc)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fatalf("server: %v", err)
		}
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	log.Printf("shutting down...")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
	flushCounters()
	for i := 0; i < 80 && len(wq) > 0; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)
	log.Printf("bye")
}
