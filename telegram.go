package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"time"
)

type tgMsg struct{ token, chat, text string }

var tgQ = make(chan tgMsg, 512)
var tgHC = &http.Client{Timeout: 12 * time.Second}

func tgWorker() {
	for m := range tgQ {
		for try := 0; try < 3; try++ {
			code, body, err := tgSend(m.token, m.chat, m.text)
			if err == nil && code == 200 {
				break
			}
			if code == 429 {
				time.Sleep(3 * time.Second)
				continue
			}
			if code >= 400 && code < 500 {
				log.Printf("telegram %d: %s", code, trunc(body, 200))
				break
			}
			time.Sleep(time.Duration(try+1) * time.Second)
		}
		time.Sleep(60 * time.Millisecond)
	}
}

func tgSend(token, chat, text string) (int, string, error) {
	b, _ := json.Marshal(map[string]any{"chat_id": chat, "text": text, "parse_mode": "HTML", "disable_web_page_preview": true})
	resp, err := tgHC.Post("https://api.telegram.org/bot"+token+"/sendMessage", "application/json", bytes.NewReader(b))
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(rb), nil
}

func esc(s string) string { return html.EscapeString(s) }

// notify sends a Telegram message to every global bot subscribed to ev and to the link's own bot (if enabled).
func notify(ev string, s Sess, l *Link) {
	st := getSettings()
	title := s.LTitle
	if l != nil && l.Title != "" {
		title = l.Title
	}
	icon := map[string]string{"start": "🟡 Session started", "arrive": "🟢 User arrived on website", "complete": "✅ Shortener completed", "fail": "❌ Session failed (expired)"}[ev]
	txt := fmt.Sprintf("<b>%s</b>\nLink: <b>%s</b> (/%s)\nSession: <code>%s</code>\nStep: %d/%d\nSource: %s\nIP: <code>%s</code> · %s\nDevice: %s\nFP: <code>%s</code>\nTime: %s",
		icon, esc(title), esc(s.Code), esc(s.ID), s.Step+1, s.Pages, esc(s.Src), esc(s.IP), esc(s.CC), esc(s.Dev), esc(trunc(s.FP, 12)),
		time.Now().In(loc).Format("02 Jan 15:04:05"))
	if ev == "complete" && s.Finished > 0 && s.Started > 0 {
		txt += fmt.Sprintf("\nTook: %ds", (s.Finished-s.Started)/1000)
	}
	for _, b := range st.Bots {
		if !b.Active || b.Token == "" || !contains(b.Events, ev) {
			continue
		}
		for _, c := range b.ChatIDs {
			enqTG(tgMsg{b.Token, c, txt})
		}
	}
	if l != nil && l.TG != nil && l.TG.Enabled && l.TG.Token != "" && l.TG.ChatID != "" {
		enqTG(tgMsg{l.TG.Token, l.TG.ChatID, txt})
	}
}

func enqTG(m tgMsg) {
	select {
	case tgQ <- m:
	default:
		log.Printf("telegram queue full, dropping message")
	}
}

func contains(a []string, v string) bool {
	for _, x := range a {
		if x == v {
			return true
		}
	}
	return false
}
