package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A client against server that never really sleeps, and records the waits it would have taken.
func testClient(t *testing.T, server *httptest.Server) (*Client, *[]time.Duration) {
	t.Helper()
	waits := &[]time.Duration{}
	c := New(server.URL, "am_test_key", "terraform-provider-agentmail/test",
		WithRetries(3, 100*time.Millisecond, time.Second))
	c.sleep = func(_ context.Context, d time.Duration) error {
		*waits = append(*waits, d)
		return nil
	}
	return c, waits
}

func TestDoSendsAuthAndDecodes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer am_test_key" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("User-Agent"); got != "terraform-provider-agentmail/test" {
			t.Errorf("User-Agent = %q", got)
		}
		if r.URL.Path != "/v0/webhooks" || r.Method != http.MethodPost {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["url"] != "https://example.com/hook" {
			t.Errorf("body = %v, %v", body, err)
		}
		_, _ = w.Write([]byte(`{"webhook_id":"ep_1"}`))
	}))
	defer server.Close()
	c, _ := testClient(t, server)

	var out struct {
		WebhookID string `json:"webhook_id"`
	}
	err := c.Do(context.Background(), Request{
		Method: http.MethodPost, Path: "/webhooks", Body: map[string]string{"url": "https://example.com/hook"},
	}, &out)
	if err != nil || out.WebhookID != "ep_1" {
		t.Fatalf("Do = %v, %+v", err, out)
	}
}

func TestDoRetries429HonoringRetryAfter(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	c, waits := testClient(t, server)

	// A POST that is not repeatable is still retried on a 429: the API answered it without acting.
	if err := c.Do(context.Background(), Request{Method: http.MethodPost, Path: "/x"}, nil); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
	// Retry-After of 2s, capped at the 1s maximum backoff.
	if len(*waits) != 1 || (*waits)[0] != time.Second {
		t.Fatalf("waits = %v", *waits)
	}
}

func TestDoRetries5xxOnlyWhenRepeatable(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()
	c, _ := testClient(t, server)

	err := c.Do(context.Background(), Request{Method: http.MethodPost, Path: "/x"}, nil)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadGateway || calls.Load() != 1 {
		t.Fatalf("POST: err = %v, calls = %d", err, calls.Load())
	}

	calls.Store(0)
	err = c.Do(context.Background(), Request{Method: http.MethodGet, Path: "/x"}, nil)
	if !errors.As(err, &apiErr) || calls.Load() != 4 {
		t.Fatalf("GET: err = %v, calls = %d (want 1 try + 3 retries)", err, calls.Load())
	}

	calls.Store(0)
	_ = c.Do(context.Background(), Request{Method: http.MethodPost, Path: "/x", Repeatable: true}, nil)
	if calls.Load() != 4 {
		t.Fatalf("repeatable POST: calls = %d", calls.Load())
	}
}

func TestErrorCarriesTheAPIsFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"name":"ConflictError","code":"idempotency_conflict","message":"client_id 'x' is already used","fix":"Choose another client_id."}`))
	}))
	defer server.Close()
	c, _ := testClient(t, server)

	err := c.Do(context.Background(), Request{Method: http.MethodPost, Path: "/api-keys"}, nil)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != "idempotency_conflict" {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"409", "ConflictError", "idempotency_conflict", "already used", "Choose another"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q is missing %q", err.Error(), want)
		}
	}
	if IsNotFound(err) {
		t.Error("IsNotFound on a 409")
	}
}

func TestIsNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"name":"NotFoundError","message":"Webhook not found"}`))
	}))
	defer server.Close()
	c, _ := testClient(t, server)

	if err := c.Do(context.Background(), Request{Method: http.MethodGet, Path: "/webhooks/ep_1"}, nil); !IsNotFound(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestBackoffIsBounded(t *testing.T) {
	c := New("", "k", "ua", WithRetries(10, 100*time.Millisecond, time.Second))
	for attempt := range 10 {
		if d := c.backoff(attempt, ""); d < 0 || d > time.Second {
			t.Fatalf("attempt %d: backoff %v", attempt, d)
		}
	}
	if d := c.backoff(0, "3"); d != time.Second {
		t.Fatalf("Retry-After over the cap: %v", d)
	}
	if d := c.backoff(0, "Wed, 21 Oct 2015 07:28:00 GMT"); d < 0 || d > 100*time.Millisecond {
		t.Fatalf("an HTTP-date Retry-After falls back to backoff: %v", d)
	}
}
