package push

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	webpush "github.com/SherClockHolmes/webpush-go"
)

// 実在しうる形の購読鍵 (受信側の ECDH 公開鍵と auth) を作る
func testSubscription(t *testing.T, endpoint string) webpush.Subscription {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	rand.Read(auth)
	return webpush.Subscription{Endpoint: endpoint, Keys: webpush.Keys{
		P256dh: base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		Auth:   base64.RawURLEncoding.EncodeToString(auth),
	}}
}

func TestKeysPersistAndSubscriptionsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Subscribe(testSubscription(t, "https://push.example/a")); err != nil {
		t.Fatal(err)
	}
	// 同じ endpoint は置き換え
	if err := s.Subscribe(testSubscription(t, "https://push.example/a")); err != nil {
		t.Fatal(err)
	}
	s2, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s2.PublicKey() != s.PublicKey() || s2.Count() != 1 {
		t.Fatalf("keys or subscriptions not persisted: count=%d", s2.Count())
	}
	if err := s.Subscribe(webpush.Subscription{Endpoint: "x"}); err == nil {
		t.Fatal("incomplete subscription should be rejected")
	}
}

func TestSendDropsGoneSubscriptions(t *testing.T) {
	var hits atomic.Int32
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") == "" || r.Header.Get("Content-Encoding") != "aes128gcm" {
			t.Errorf("missing VAPID auth or encryption headers")
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer ok.Close()
	gone := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
	}))
	defer gone.Close()

	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.Subscribe(testSubscription(t, ok.URL+"/a"))
	s.Subscribe(testSubscription(t, gone.URL+"/b"))

	sent, err := s.Send(context.Background(), Message{Title: "t", Body: "b", Tag: "w1:p1#3"})
	if err != nil || sent != 1 || hits.Load() != 1 {
		t.Fatalf("sent=%d err=%v hits=%d", sent, err, hits.Load())
	}
	if s.Count() != 1 {
		t.Fatalf("gone subscription should be removed, count=%d", s.Count())
	}
}

func TestTopicSanitized(t *testing.T) {
	if got := topic("w1A:p7E#12"); got != "w1Ap7E12" {
		t.Fatalf("got %q", got)
	}
}
