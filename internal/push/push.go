// Package push はブラウザ (ホーム画面に追加した PWA を含む) への Web Push 通知を送る。
//
// VAPID 鍵は初回に生成して ~/.config/tmuxui/push/vapid.json に保存し、購読 (端末ごとの送り先) は
// subscriptions.json に保存する。通知の中身は Apple / Google の通知サーバーを経由して端末に届く。
package push

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	webpush "github.com/SherClockHolmes/webpush-go"
)

// subscriber は VAPID の sub。Apple の通知サーバーは mailto: か https: の URL を要求する。
const subscriber = "https://github.com/BambooTuna/tmuxui"

// Message は通知 1 件。URL はタップしたときに開く tmuxui 内のパス。
type Message struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url,omitempty"`
	Tag   string `json:"tag,omitempty"` // 同じ tag の通知は端末上で置き換わる
}

type vapidKeys struct {
	Public  string `json:"public"`
	Private string `json:"private"`
}

type Service struct {
	dir    string
	keys   vapidKeys
	client webpush.HTTPClient

	mu   sync.Mutex
	subs []webpush.Subscription
}

// New は鍵と購読を読み込む (鍵が無ければ作る)。
func New(dir string) (*Service, error) {
	s := &Service{dir: dir, client: http.DefaultClient}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if b, err := os.ReadFile(s.path("vapid.json")); err == nil {
		json.Unmarshal(b, &s.keys)
	}
	if s.keys.Public == "" || s.keys.Private == "" {
		priv, pub, err := webpush.GenerateVAPIDKeys()
		if err != nil {
			return nil, err
		}
		s.keys = vapidKeys{Public: pub, Private: priv}
		b, _ := json.Marshal(s.keys)
		if err := os.WriteFile(s.path("vapid.json"), b, 0o600); err != nil {
			return nil, err
		}
	}
	if b, err := os.ReadFile(s.path("subscriptions.json")); err == nil {
		json.Unmarshal(b, &s.subs)
	}
	return s, nil
}

// DefaultDir は ~/.config/tmuxui/push。
func DefaultDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "tmuxui", "push")
}

func (s *Service) path(name string) string { return filepath.Join(s.dir, name) }

func (s *Service) PublicKey() string { return s.keys.Public }

func (s *Service) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subs)
}

// Subscribe は端末の購読を登録する (同じ endpoint なら置き換える)。
func (s *Service) Subscribe(sub webpush.Subscription) error {
	if sub.Endpoint == "" || sub.Keys.Auth == "" || sub.Keys.P256dh == "" {
		return fmt.Errorf("購読情報が不完全です")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(sub.Endpoint)
	s.subs = append(s.subs, sub)
	return s.saveLocked()
}

func (s *Service) Unsubscribe(endpoint string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(endpoint)
	return s.saveLocked()
}

func (s *Service) removeLocked(endpoint string) {
	kept := s.subs[:0]
	for _, x := range s.subs {
		if x.Endpoint != endpoint {
			kept = append(kept, x)
		}
	}
	s.subs = kept
}

func (s *Service) saveLocked() error {
	b, _ := json.Marshal(s.subs)
	return os.WriteFile(s.path("subscriptions.json"), b, 0o600)
}

// Send は登録済みの全端末に送る。端末側で購読が消えたもの (404/410) は登録から外す。
// 返り値は届けられた端末数。
func (s *Service) Send(ctx context.Context, m Message) (int, error) {
	payload, _ := json.Marshal(m)
	s.mu.Lock()
	subs := append([]webpush.Subscription{}, s.subs...)
	s.mu.Unlock()

	sent := 0
	var lastErr error
	for i := range subs {
		resp, err := webpush.SendNotificationWithContext(ctx, payload, &subs[i], &webpush.Options{
			HTTPClient:      s.client,
			Subscriber:      subscriber,
			VAPIDPublicKey:  s.keys.Public,
			VAPIDPrivateKey: s.keys.Private,
			TTL:             60 * 60,
			Urgency:         webpush.UrgencyHigh,
			Topic:           topic(m.Tag),
		})
		if err != nil {
			lastErr = err
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
			log.Printf("push: 購読が無効になったため削除します (%d)", resp.StatusCode)
			s.Unsubscribe(subs[i].Endpoint)
		case resp.StatusCode/100 != 2:
			lastErr = fmt.Errorf("push: HTTP %d: %s", resp.StatusCode, body)
		default:
			sent++
		}
	}
	return sent, lastErr
}

// topic は Topic ヘッダ (未配達の同じ通知をまとめる)。使える文字は URL-safe base64 の 32 文字まで。
func topic(tag string) string {
	out := make([]byte, 0, 32)
	for _, c := range []byte(tag) {
		if len(out) == 32 {
			break
		}
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			out = append(out, c)
		}
	}
	return string(out)
}
