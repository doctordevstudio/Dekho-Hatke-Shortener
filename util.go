package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

type ctxKey int

const (
	kIP ctxKey = iota
	kCC
)

var loc = time.UTC

func nowMs() int64                { return time.Now().UnixMilli() }
func dayOf(ms int64) string       { return time.UnixMilli(ms).In(loc).Format("2006-01-02") }
func hourOf(ms int64) string      { return time.UnixMilli(ms).In(loc).Format("15") }
func pad13(ms int64) string       { return fmt.Sprintf("%013d", ms) }
func randHex(n int) string        { b := make([]byte, n); rand.Read(b); return hex.EncodeToString(b) }
func randToken(n int) string      { b := make([]byte, n); rand.Read(b); return base64.RawURLEncoding.EncodeToString(b) }
func newID() string               { return pad13(nowMs()) + randHex(4) }
func sha(s string) string         { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func ctEq(a, b string) bool       { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
func clientIP(r *http.Request) string { v, _ := r.Context().Value(kIP).(string); return v }
func clientCC(r *http.Request) string { v, _ := r.Context().Value(kCC).(string); return v }
func withCtx(r *http.Request, ip, cc string) *http.Request {
	ctx := context.WithValue(r.Context(), kIP, ip)
	ctx = context.WithValue(ctx, kCC, cc)
	return r.WithContext(ctx)
}

const codeAlpha = "abcdefghjkmnpqrstuvwxyz23456789"

func randCode(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	for i := range b {
		b[i] = codeAlpha[int(b[i])%len(codeAlpha)]
	}
	return string(b)
}

var reservedCodes = map[string]bool{"about": true, "blog": true, "tools": true, "admin": true, "terms": true, "legal": true, "login": true, "api": true, "health": true, "go": true, "contact": true, "assets": true, "privacy": true}

var (
	reFP   = regexp.MustCompile(`^[a-f0-9]{32,64}$`)
	reCode = regexp.MustCompile(`^[a-z0-9]{4,12}$`)
	rePK   = regexp.MustCompile(`[^a-z0-9~_-]`)
	reUser = regexp.MustCompile(`^[a-z0-9_.-]{3,32}$`)
	reDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

func cleanFP(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if reFP.MatchString(s) {
		return s
	}
	return ""
}

func normPath(p string) string {
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	p = strings.ToLower(strings.TrimSpace(p))
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if len(p) > 120 {
		p = p[:120]
	}
	last := p[strings.LastIndex(p, "/")+1:]
	if !strings.HasSuffix(p, "/") && !strings.Contains(last, ".") {
		p += "/"
	}
	return p
}

func pageKey(p string) string {
	p = strings.Trim(normPath(p), "/")
	if p == "" {
		return "home"
	}
	return rePK.ReplaceAllString(strings.ReplaceAll(p, "/", "~"), "")
}

func keyToPath(k string) string {
	if k == "home" {
		return "/"
	}
	return "/" + strings.ReplaceAll(k, "~", "/") + "/"
}

func parseUA(ua string) (dev, osn, br string) {
	l := strings.ToLower(ua)
	switch {
	case strings.Contains(l, "ipad") || strings.Contains(l, "tablet"):
		dev = "t"
	case strings.Contains(l, "mobi") || strings.Contains(l, "android") || strings.Contains(l, "iphone"):
		dev = "m"
	default:
		dev = "d"
	}
	switch {
	case strings.Contains(l, "android"):
		osn = "Android"
	case strings.Contains(l, "iphone") || strings.Contains(l, "ipad") || strings.Contains(l, "ios"):
		osn = "iOS"
	case strings.Contains(l, "windows"):
		osn = "Windows"
	case strings.Contains(l, "mac os"):
		osn = "macOS"
	case strings.Contains(l, "linux"):
		osn = "Linux"
	default:
		osn = "Other"
	}
	switch {
	case strings.Contains(l, "edg/"):
		br = "Edge"
	case strings.Contains(l, "samsungbrowser"):
		br = "Samsung"
	case strings.Contains(l, "firefox") || strings.Contains(l, "fxios"):
		br = "Firefox"
	case strings.Contains(l, "chrome") || strings.Contains(l, "crios"):
		br = "Chrome"
	case strings.Contains(l, "safari"):
		br = "Safari"
	default:
		br = "Other"
	}
	return
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"ok": false, "error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil && err != io.EOF {
		writeErr(w, 400, "bad json")
		return false
	}
	return true
}

func validHTTPURL(s string) bool {
	return (strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")) && len(s) < 2048 && !strings.ContainsAny(s, " \r\n\t")
}

// ---------- password hashing (PBKDF2-HMAC-SHA256, stdlib only) ----------

func pbkdf2(pw, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, pw)
	hl := prf.Size()
	nb := (keyLen + hl - 1) / hl
	dk := make([]byte, 0, nb*hl)
	u := make([]byte, hl)
	for b := 1; b <= nb; b++ {
		prf.Reset()
		prf.Write(salt)
		prf.Write([]byte{byte(b >> 24), byte(b >> 16), byte(b >> 8), byte(b)})
		dk = prf.Sum(dk)
		t := dk[len(dk)-hl:]
		copy(u, t)
		for i := 2; i <= iter; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range u {
				t[j] ^= u[j]
			}
		}
	}
	return dk[:keyLen]
}

const pbIter = 150000

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	h := pbkdf2([]byte(pw), salt, pbIter, 32)
	return fmt.Sprintf("pbkdf2$%d$%s$%s", pbIter, hex.EncodeToString(salt), hex.EncodeToString(h))
}

func checkPassword(pw, stored string) bool {
	p := strings.Split(stored, "$")
	if len(p) != 4 || p[0] != "pbkdf2" {
		return false
	}
	var it int
	if _, err := fmt.Sscanf(p[1], "%d", &it); err != nil || it < 1000 || it > 1000000 {
		return false
	}
	salt, e1 := hex.DecodeString(p[2])
	want, e2 := hex.DecodeString(p[3])
	if e1 != nil || e2 != nil {
		return false
	}
	got := pbkdf2([]byte(pw), salt, it, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ---------- token bucket rate limiter with auto-ban for abusive IPs ----------

type bucket struct {
	tok     float64
	last    time.Time
	strikes int
	ban     time.Time
}

type Limiter struct {
	mu sync.Mutex
	m  map[string]*bucket
}

func NewLimiter() *Limiter {
	l := &Limiter{m: map[string]*bucket{}}
	go func() {
		for range time.Tick(2 * time.Minute) {
			l.mu.Lock()
			for k, b := range l.m {
				if time.Since(b.last) > 15*time.Minute && time.Now().After(b.ban) {
					delete(l.m, k)
				}
			}
			l.mu.Unlock()
		}
	}()
	return l
}

func (l *Limiter) Allow(key string, perSec, burst float64) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.m[key]
	if b == nil {
		if len(l.m) > 200000 {
			l.m = map[string]*bucket{}
		}
		b = &bucket{tok: burst, last: now}
		l.m[key] = b
	}
	if now.Before(b.ban) {
		return false
	}
	b.tok += now.Sub(b.last).Seconds() * perSec
	if b.tok > burst {
		b.tok = burst
	}
	b.last = now
	if b.tok < 1 {
		b.strikes++
		if b.strikes >= 60 {
			b.ban = now.Add(10 * time.Minute)
			b.strikes = 0
		}
		return false
	}
	b.tok--
	return true
}

func isIP(s string) bool { return net.ParseIP(s) != nil }
