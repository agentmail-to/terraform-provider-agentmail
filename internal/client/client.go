// Package client is a small HTTP client for the AgentMail API, covering only what the provider manages.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL is the AgentMail API in the US. The EU API is https://api.agentmail.eu.
const DefaultBaseURL = "https://api.agentmail.to"

// Client calls the AgentMail API with one organization's API key.
type Client struct {
	baseURL    string
	apiKey     string
	userAgent  string
	httpClient *http.Client
	// Retries after the first attempt, for 429s and, on requests safe to repeat, 5xx answers and network errors.
	maxRetries int
	// The first backoff; each later one doubles, up to maxBackoff. A Retry-After header overrides it.
	baseBackoff time.Duration
	maxBackoff  time.Duration
	sleep       func(ctx context.Context, d time.Duration) error
}

// Option changes a Client's defaults.
type Option func(*Client)

// WithHTTPClient sets the underlying HTTP client.
func WithHTTPClient(httpClient *http.Client) Option {
	return func(c *Client) { c.httpClient = httpClient }
}

// WithRetries sets how many times a request is retried and the backoff between tries.
func WithRetries(maxRetries int, baseBackoff, maxBackoff time.Duration) Option {
	return func(c *Client) {
		c.maxRetries = maxRetries
		c.baseBackoff = baseBackoff
		c.maxBackoff = maxBackoff
	}
}

// New returns a Client for baseURL (DefaultBaseURL when empty) that authenticates with apiKey.
func New(baseURL, apiKey, userAgent string, options ...Option) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	c := &Client{
		baseURL:     strings.TrimRight(baseURL, "/"),
		apiKey:      apiKey,
		userAgent:   userAgent,
		httpClient:  &http.Client{Timeout: 60 * time.Second},
		maxRetries:  5,
		baseBackoff: 500 * time.Millisecond,
		maxBackoff:  30 * time.Second,
		sleep:       sleepContext,
	}
	for _, option := range options {
		option(c)
	}
	return c
}

// Error is an answer from the API outside 2xx. Name, Code, Message and Fix are the API's own error fields.
type Error struct {
	StatusCode int
	Name       string `json:"name"`
	Code       string `json:"code"`
	Message    string `json:"message"`
	Fix        string `json:"fix"`
	Errors     any    `json:"errors"`
}

func (e *Error) Error() string {
	parts := []string{fmt.Sprintf("AgentMail API returned %d", e.StatusCode)}
	if e.Name != "" {
		parts = append(parts, e.Name)
	}
	if e.Code != "" {
		parts = append(parts, "("+e.Code+")")
	}
	message := strings.Join(parts, " ")
	if e.Message != "" {
		message += ": " + e.Message
	}
	if e.Errors != nil {
		if detail, err := json.Marshal(e.Errors); err == nil {
			message += " " + string(detail)
		}
	}
	if e.Fix != "" {
		message += "\n" + e.Fix
	}
	return message
}

// IsNotFound reports whether err is the API's 404.
func IsNotFound(err error) bool {
	var apiErr *Error
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// Request is one API call. Path is relative to /v0, such as "/webhooks".
type Request struct {
	Method string
	Path   string
	Body   any
	// Headers sent as they are, such as Idempotency-Key.
	Headers map[string]string
	// Safe to send again after a 5xx or a network error, which may have reached the API. GET, PUT and DELETE always
	// are; a POST or PATCH only when the caller knows a repeat changes nothing, such as a create with a client_id.
	// A 429 is retried regardless: the API answers it before doing anything.
	Repeatable bool
}

// Do sends req and decodes a JSON answer into out, which may be nil.
func (c *Client) Do(ctx context.Context, req Request, out any) error {
	var body []byte
	if req.Body != nil {
		encoded, err := json.Marshal(req.Body)
		if err != nil {
			return fmt.Errorf("encoding request body: %w", err)
		}
		body = encoded
	}
	repeatable := req.Repeatable || req.Method == http.MethodGet || req.Method == http.MethodPut ||
		req.Method == http.MethodDelete

	for attempt := 0; ; attempt++ {
		response, err := c.send(ctx, req, body)
		if err != nil {
			if ctx.Err() != nil || !repeatable || attempt >= c.maxRetries {
				return err
			}
			if err := c.sleep(ctx, c.backoff(attempt, "")); err != nil {
				return err
			}
			continue
		}

		retryable := response.StatusCode == http.StatusTooManyRequests ||
			(repeatable && response.StatusCode >= 500)
		if retryable && attempt < c.maxRetries {
			retryAfter := response.Header.Get("Retry-After")
			drain(response)
			if err := c.sleep(ctx, c.backoff(attempt, retryAfter)); err != nil {
				return err
			}
			continue
		}
		return decode(response, out)
	}
}

func (c *Client) send(ctx context.Context, req Request, body []byte) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, req.Method, c.baseURL+"/v0"+req.Path, reader)
	if err != nil {
		return nil, err
	}
	httpRequest.Header.Set("Authorization", "Bearer "+c.apiKey)
	httpRequest.Header.Set("Accept", "application/json")
	httpRequest.Header.Set("User-Agent", c.userAgent)
	if body != nil {
		httpRequest.Header.Set("Content-Type", "application/json")
	}
	for name, value := range req.Headers {
		httpRequest.Header.Set(name, value)
	}
	return c.httpClient.Do(httpRequest)
}

// The wait before retry number attempt+1: the server's Retry-After when it gives one in seconds, otherwise an
// exponential backoff with full jitter, both capped at maxBackoff.
func (c *Client) backoff(attempt int, retryAfter string) time.Duration {
	if seconds, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && seconds >= 0 {
		return min(time.Duration(seconds)*time.Second, c.maxBackoff)
	}
	ceiling := min(c.baseBackoff<<attempt, c.maxBackoff)
	if ceiling <= 0 {
		return 0
	}
	return time.Duration(rand.Int64N(int64(ceiling) + 1))
}

func decode(response *http.Response, out any) error {
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return fmt.Errorf("reading response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		apiErr := &Error{StatusCode: response.StatusCode}
		if len(data) > 0 && json.Unmarshal(data, apiErr) != nil {
			apiErr.Message = strings.TrimSpace(string(data))
		}
		return apiErr
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}
	return nil
}

func drain(response *http.Response) {
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
