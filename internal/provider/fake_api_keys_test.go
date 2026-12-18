package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

// The permission flags the fake knows, standing in for the API's full list: reads return every one, true or false.
var fakePermissionFlags = []string{"inbox_read", "message_read", "message_send", "webhook_read", "webhook_create", "domain_read"}

// APIKey returns a copy of the stored key, without its secret.
func (f *fakeAPI) APIKey(id string) *client.APIKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	if key := f.findAPIKey(id); key != nil {
		copied := *key
		copied.APIKey = ""
		return &copied
	}
	return nil
}

func (f *fakeAPI) findAPIKey(id string) *client.APIKey {
	if key, ok := f.apiKeys[id]; ok {
		return key
	}
	for _, key := range f.apiKeys {
		if key.ClientID != "" && key.ClientID == id {
			return key
		}
	}
	return nil
}

// A key as the API answers for it: every flag, true or false, and no secret unless asked.
func fakeAPIKeyBody(key *client.APIKey, withSecret bool) client.APIKey {
	copied := *key
	if !withSecret {
		copied.APIKey = ""
	}
	if key.Permissions != nil {
		copied.Permissions = map[string]bool{}
		for _, flag := range fakePermissionFlags {
			copied.Permissions[flag] = key.Permissions[flag]
		}
	}
	return copied
}

// Handles the API key routes; false for any other path.
func (f *fakeAPI) handleAPIKey(w http.ResponseWriter, r *http.Request, path, now string) bool {
	podID, inboxID := "", ""
	for _, prefix := range []string{"/pods/", "/inboxes/"} {
		if rest, ok := strings.CutPrefix(path, prefix); ok {
			scope, after, ok := strings.Cut(rest, "/")
			if !ok || !strings.HasPrefix(after, "api-keys") {
				return false
			}
			if prefix == "/pods/" {
				podID = scope
			} else {
				inboxID, podID = strings.ToLower(scope), fakeDefaultPod
			}
			path = "/" + after
		}
	}
	if path != "/api-keys" && !strings.HasPrefix(path, "/api-keys/") {
		return false
	}

	if r.Method == http.MethodPost && path == "/api-keys" {
		var body client.CreateAPIKey
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.ClientID != "" && f.findAPIKey(body.ClientID) != nil {
			writeJSON(w, http.StatusConflict, map[string]string{
				"name": "ConflictError", "code": "idempotency_conflict",
				"message": fmt.Sprintf("client_id '%s' is already used by another API key in this organization", body.ClientID),
			})
			return true
		}
		for name := range body.Permissions {
			if !strings.Contains(strings.Join(fakePermissionFlags, " "), name) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"name": "ValidationError", "message": "unknown permission " + name})
				return true
			}
		}
		f.next++
		expires := ""
		if body.ExpiresAt != "" {
			parsed, _ := time.Parse(time.RFC3339, body.ExpiresAt)
			expires = parsed.UTC().Format("2006-01-02T15:04:05.000Z")
		}
		key := &client.APIKey{
			APIKeyID: fmt.Sprintf("00000000-0000-4000-8000-%012d", f.next), APIKey: fmt.Sprintf("am_us_secret_%d", f.next),
			Prefix: "am_us_secre", Name: body.Name, ClientID: body.ClientID, PodID: podID, InboxID: inboxID,
			Permissions: body.Permissions, ExpiresAt: expires, CreatedAt: now,
		}
		f.apiKeys[key.APIKeyID] = key
		writeJSON(w, http.StatusOK, fakeAPIKeyBody(key, true))
		return true
	}

	key := f.findAPIKey(strings.TrimPrefix(path, "/api-keys/"))
	if key == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"name": "NotFoundError", "message": "API Key not found"})
		return true
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, fakeAPIKeyBody(key, false))
	case http.MethodPatch:
		var body client.UpdateAPIKey
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Name != nil {
			key.Name = *body.Name
		}
		if body.Permissions != nil {
			if key.Permissions == nil {
				key.Permissions = map[string]bool{}
			}
			for name, on := range body.Permissions { // merged, as the API does
				key.Permissions[name] = on
			}
		}
		writeJSON(w, http.StatusOK, fakeAPIKeyBody(key, false))
	case http.MethodDelete:
		delete(f.apiKeys, key.APIKeyID)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"name": "NotFoundError"})
	}
	return true
}

// A key made in the console, without a secret the fake will ever return.
var fakeKey = client.APIKey{
	APIKeyID: "00000000-0000-4000-8000-00000000c0de", Prefix: "am_us_conso", Name: "console key", ClientID: "console-key",
	Permissions: map[string]bool{"domain_read": true}, ExpiresAt: "2030-06-01T00:00:00.000Z", CreatedAt: "2026-01-01T00:00:00Z",
}
