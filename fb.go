package main

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// FB is a tiny Firebase Realtime Database REST client authenticated with a service account.
type FB struct {
	base     string
	hc       *http.Client
	mu       sync.Mutex
	tok      string
	exp      time.Time
	email    string
	key      *rsa.PrivateKey
	tokenURI string
}

type saFile struct {
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

func newFB(dbURL string, sa []byte) (*FB, error) {
	var f saFile
	if err := json.Unmarshal(sa, &f); err != nil {
		return nil, fmt.Errorf("serviceAccount.json invalid: %w", err)
	}
	blk, _ := pem.Decode([]byte(f.PrivateKey))
	if blk == nil {
		return nil, errors.New("serviceAccount.json: bad private_key")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("service account key is not RSA")
	}
	if f.TokenURI == "" {
		f.TokenURI = "https://oauth2.googleapis.com/token"
	}
	return &FB{
		base: strings.TrimRight(dbURL, "/"), email: f.ClientEmail, key: rk, tokenURI: f.TokenURI,
		hc: &http.Client{Timeout: 20 * time.Second},
	}, nil
}

func (f *FB) token() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tok != "" && time.Until(f.exp) > 2*time.Minute {
		return f.tok, nil
	}
	b64 := base64.RawURLEncoding
	hdr := b64.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	now := time.Now().Unix()
	cl, _ := json.Marshal(map[string]any{
		"iss": f.email, "aud": f.tokenURI, "iat": now, "exp": now + 3600,
		"scope": "https://www.googleapis.com/auth/firebase.database https://www.googleapis.com/auth/userinfo.email",
	})
	unsigned := hdr + "." + b64.EncodeToString(cl)
	h := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, h[:])
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {unsigned + "." + b64.EncodeToString(sig)}}
	resp, err := f.hc.PostForm(f.tokenURI, form)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.AccessToken == "" {
		return "", fmt.Errorf("token exchange failed: %d %s", resp.StatusCode, string(body))
	}
	f.tok = out.AccessToken
	f.exp = time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)
	return f.tok, nil
}

// Raw performs a request; returns body, status.
func (f *FB) Raw(method, path string, q url.Values, body []byte, hdr map[string]string) ([]byte, int, error) {
	u := f.base + "/" + strings.Trim(path, "/") + ".json"
	if strings.Trim(path, "/") == "" {
		u = f.base + "/.json"
	}
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var last error
	for try := 0; try < 3; try++ {
		tok, err := f.token()
		if err != nil {
			last = err
			time.Sleep(time.Duration(try+1) * 400 * time.Millisecond)
			continue
		}
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, _ := http.NewRequest(method, u, rd)
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := f.hc.Do(req)
		if err != nil {
			last = err
			time.Sleep(time.Duration(try+1) * 400 * time.Millisecond)
			continue
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == 401 {
			f.mu.Lock()
			f.tok = ""
			f.mu.Unlock()
			last = fmt.Errorf("firebase 401: %s", string(b))
			continue
		}
		if resp.StatusCode >= 500 {
			last = fmt.Errorf("firebase %d: %s", resp.StatusCode, string(b))
			time.Sleep(time.Duration(try+1) * 400 * time.Millisecond)
			continue
		}
		return b, resp.StatusCode, nil
	}
	return nil, 0, last
}

func (f *FB) check(b []byte, code int, err error, what string) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	if code < 200 || code > 299 {
		return nil, fmt.Errorf("firebase %s: %d %s", what, code, strings.TrimSpace(string(b)))
	}
	return b, nil
}

func (f *FB) Get(path string, q url.Values, out any) error {
	b, code, err := f.Raw("GET", path, q, nil, nil)
	b, err = f.check(b, code, err, "GET "+path)
	if err != nil {
		return err
	}
	if string(bytes.TrimSpace(b)) == "null" || len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, out)
}

func (f *FB) PutRaw(path string, body []byte) error {
	b, code, err := f.Raw("PUT", path, nil, body, nil)
	_, err = f.check(b, code, err, "PUT "+path)
	return err
}

func (f *FB) PatchRaw(path string, body []byte) error {
	b, code, err := f.Raw("PATCH", path, nil, body, nil)
	_, err = f.check(b, code, err, "PATCH "+path)
	return err
}

func (f *FB) Put(path string, v any) error {
	b, _ := json.Marshal(v)
	return f.PutRaw(path, b)
}

func (f *FB) Patch(path string, v any) error {
	b, _ := json.Marshal(v)
	return f.PatchRaw(path, b)
}

// PutIfAbsent writes only if the location is empty. Returns true if written.
func (f *FB) PutIfAbsent(path string, v any) (bool, error) {
	body, _ := json.Marshal(v)
	b, code, err := f.Raw("PUT", path, nil, body, map[string]string{"if-match": "null_etag"})
	if err != nil {
		return false, err
	}
	if code == 412 {
		return false, nil
	}
	_, err = f.check(b, code, nil, "PUTIF "+path)
	return err == nil, err
}

func jq(s string) string { b, _ := json.Marshal(s); return string(b) }

// kv is one child returned from an ordered query.
type kv struct {
	Key  string
	Sort string
	Raw  json.RawMessage
}

// Query reads children ordered by `order` ("$key" or a child field) within [start,end], newest(last) `limit` items,
// returned sorted DESCENDING by the sort value. Only the needed rows are downloaded.
func (f *FB) Query(path, order, start, end string, limit int) ([]kv, error) {
	q := url.Values{}
	q.Set("orderBy", jq(order))
	if start != "" {
		q.Set("startAt", jq(start))
	}
	if end != "" {
		q.Set("endAt", jq(end))
	}
	if limit > 0 {
		q.Set("limitToLast", fmt.Sprint(limit))
	}
	var m map[string]json.RawMessage
	if err := f.Get(path, q, &m); err != nil {
		return nil, err
	}
	return sortKV(m, order), nil
}

func (f *FB) Equal(path, order, val string) ([]kv, error) {
	q := url.Values{}
	q.Set("orderBy", jq(order))
	q.Set("equalTo", jq(val))
	var m map[string]json.RawMessage
	if err := f.Get(path, q, &m); err != nil {
		return nil, err
	}
	return sortKV(m, order), nil
}

func (f *FB) EqualNum(path, order string, val int) ([]kv, error) {
	q := url.Values{}
	q.Set("orderBy", jq(order))
	q.Set("equalTo", fmt.Sprint(val))
	var m map[string]json.RawMessage
	if err := f.Get(path, q, &m); err != nil {
		return nil, err
	}
	return sortKV(m, order), nil
}

func sortKV(m map[string]json.RawMessage, order string) []kv {
	out := make([]kv, 0, len(m))
	for k, raw := range m {
		sv := k
		if order != "$key" {
			var c map[string]json.RawMessage
			if json.Unmarshal(raw, &c) == nil {
				var s string
				if json.Unmarshal(c[order], &s) == nil {
					sv = s
				}
			}
		}
		out = append(out, kv{Key: k, Sort: sv, Raw: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Sort > out[j].Sort })
	return out
}
