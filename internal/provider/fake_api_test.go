package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

// fakeAPI is an in-memory stand-in for the parts of the AgentMail API the provider calls, behaving as the API does
// where the provider depends on it: URLs normalized, creates idempotent on client_id, a rotation's Idempotency-Key
// returning its first answer. Acceptance tests (TF_ACC) run the same steps against the real API.
type fakeAPI struct {
	t        *testing.T
	server   *httptest.Server
	mu       sync.Mutex
	webhooks map[string]*client.Webhook
	rotated  map[string]*client.Webhook
	next     int
	domains  map[string]*client.Domain
	// Domains whose inboxes block their delete, and how many more gets of a domain leave its records out.
	domainInboxes  map[string]bool
	recordlessGets map[string]int
	partialGets    int // Number of domain GETs returning only the first record.
	verifyCalls    map[string]int
	// After a verify call, how many more gets of the domain before it reads VERIFIED; -1 never.
	verifiesAfterGets map[string]int
	inboxes           map[string]*client.Inbox
	// Addresses whose inbox is being deleted, and for how many more requests.
	inboxDeleting map[string]int
	apiKeys       map[string]*client.APIKey
	pods          map[string]*client.Pod
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{
		t: t, webhooks: map[string]*client.Webhook{}, rotated: map[string]*client.Webhook{},
		domains: map[string]*client.Domain{}, domainInboxes: map[string]bool{}, recordlessGets: map[string]int{},
		verifyCalls: map[string]int{}, verifiesAfterGets: map[string]int{},
		inboxes: map[string]*client.Inbox{}, inboxDeleting: map[string]int{}, apiKeys: map[string]*client.APIKey{},
		pods: map[string]*client.Pod{},
	}
	f.server = httptest.NewTLSServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

// Provider factories whose provider trusts the fake's TLS certificate. Configs set base_url to f.server.URL.
func (f *fakeAPI) factories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"agentmail": providerserver.NewProtocol6WithError(&agentmailProvider{version: "test", httpClient: f.server.Client()}),
	}
}

func (f *fakeAPI) providerConfig() string {
	return fmt.Sprintf("provider \"agentmail\" {\n  api_key  = \"am_test\"\n  base_url = %q\n}\n", f.server.URL)
}

// Webhook returns a copy of the stored webhook named by id or client_id.
func (f *fakeAPI) Webhook(id string) *client.Webhook {
	f.mu.Lock()
	defer f.mu.Unlock()
	if w := f.find(id); w != nil {
		copied := *w
		return &copied
	}
	return nil
}

// Change edits a stored webhook out of band, as the console would.
func (f *fakeAPI) Change(id string, edit func(*client.Webhook)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	edit(f.find(id))
}

func (f *fakeAPI) find(id string) *client.Webhook {
	if w, ok := f.webhooks[id]; ok {
		return w
	}
	for _, w := range f.webhooks {
		if w.ClientID != "" && w.ClientID == id {
			return w
		}
	}
	return nil
}

func (f *fakeAPI) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.webhooks)
}

func normalizeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Host = strings.ToLower(u.Host)
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String()
}

func (f *fakeAPI) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer am_test" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"name": "UnauthorizedError"})
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/v0")
	now := time.Now().UTC().Format(time.RFC3339Nano)

	if f.handleDomain(w, r, path, now) || f.handleAPIKey(w, r, path, now) || f.handleInbox(w, r, path, now) ||
		f.handlePod(w, r, path) {
		return
	}

	switch {
	case r.Method == http.MethodGet && path == "/webhooks":
		// Two to a page, so a list follows next_page_token; newest first, with no secrets, as the API lists them.
		var all []client.Webhook
		for _, webhook := range f.webhooks {
			listed := *webhook
			listed.Secret = ""
			all = append(all, listed)
		}
		slices.SortFunc(all, func(a, b client.Webhook) int { return strings.Compare(b.WebhookID, a.WebhookID) })
		start := 0
		if token := r.URL.Query().Get("page_token"); token != "" {
			_, _ = fmt.Sscanf(token, "page-%d", &start)
		}
		end := min(start+2, len(all))
		page := map[string]any{"count": end - start, "webhooks": all[start:end]}
		if end < len(all) {
			page["next_page_token"] = fmt.Sprintf("page-%d", end)
		}
		writeJSON(w, http.StatusOK, page)

	case r.Method == http.MethodPost && path == "/webhooks":
		var body client.CreateWebhook
		_ = json.NewDecoder(r.Body).Decode(&body)
		if existing := f.find(body.ClientID); body.ClientID != "" && existing != nil {
			writeJSON(w, http.StatusOK, existing)
			return
		}
		f.next++
		webhook := &client.Webhook{
			WebhookID: fmt.Sprintf("ep_%d", f.next), ClientID: body.ClientID, URL: normalizeURL(body.URL),
			Description: body.Description, EventTypes: body.EventTypes, PodIDs: body.PodIDs,
			InboxIDs: lower(body.InboxIDs), Enabled: true, Secret: fmt.Sprintf("whsec_%d_0", f.next),
			CreatedAt: now, UpdatedAt: now,
		}
		f.webhooks[webhook.WebhookID] = webhook
		writeJSON(w, http.StatusOK, webhook)

	case strings.HasPrefix(path, "/webhooks/"):
		rest := strings.TrimPrefix(path, "/webhooks/")
		id, action, _ := strings.Cut(rest, "/")
		webhook := f.find(id)
		if webhook == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"name": "NotFoundError", "message": "Webhook not found"})
			return
		}
		switch {
		case r.Method == http.MethodGet && action == "":
			writeJSON(w, http.StatusOK, webhook)
		case r.Method == http.MethodPatch && action == "":
			var body map[string]json.RawMessage
			_ = json.NewDecoder(r.Body).Decode(&body)
			for key, raw := range body {
				switch key {
				case "url":
					var v string
					_ = json.Unmarshal(raw, &v)
					webhook.URL = normalizeURL(v)
				case "description":
					var v *string
					_ = json.Unmarshal(raw, &v)
					webhook.Description = ""
					if v != nil {
						webhook.Description = *v
					}
				case "event_types":
					_ = json.Unmarshal(raw, &webhook.EventTypes)
				case "enabled":
					_ = json.Unmarshal(raw, &webhook.Enabled)
				case "add_pod_ids", "remove_pod_ids", "add_inbox_ids", "remove_inbox_ids":
					var ids []string
					_ = json.Unmarshal(raw, &ids)
					target := &webhook.PodIDs
					if strings.Contains(key, "inbox") {
						target, ids = &webhook.InboxIDs, lower(ids)
					}
					if strings.HasPrefix(key, "add_") {
						for _, id := range ids {
							if !slices.Contains(*target, id) {
								*target = append(*target, id)
							}
						}
					} else {
						*target = slices.DeleteFunc(*target, func(id string) bool { return slices.Contains(ids, id) })
					}
				default:
					writeJSON(w, http.StatusBadRequest, map[string]string{"name": "ValidationError", "message": "unknown field " + key})
					return
				}
			}
			webhook.UpdatedAt = now
			writeJSON(w, http.StatusOK, webhook)
		case r.Method == http.MethodPost && action == "rotate-secret":
			key := r.Header.Get("Idempotency-Key")
			if first, ok := f.rotated[key]; ok && key != "" {
				writeJSON(w, http.StatusOK, first)
				return
			}
			webhook.Secret = webhook.Secret + "r"
			webhook.UpdatedAt = now
			copied := *webhook
			f.rotated[key] = &copied
			writeJSON(w, http.StatusOK, webhook)
		case r.Method == http.MethodDelete && action == "":
			delete(f.webhooks, webhook.WebhookID)
			w.WriteHeader(http.StatusNoContent)
		default:
			writeJSON(w, http.StatusNotFound, map[string]string{"name": "NotFoundError"})
		}

	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"name": "NotFoundError"})
	}
}

func lower(values []string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = strings.ToLower(v)
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
