package client

import (
	"context"
	"net/http"
	"net/url"
	"slices"
)

// APIKey is a bearer API key as the API returns it. APIKey (the secret) is returned by create only.
type APIKey struct {
	APIKeyID    string          `json:"api_key_id"`
	APIKey      string          `json:"api_key,omitempty"`
	Prefix      string          `json:"prefix"`
	Name        string          `json:"name"`
	ClientID    string          `json:"client_id,omitempty"`
	PodID       string          `json:"pod_id,omitempty"`
	InboxID     string          `json:"inbox_id,omitempty"`
	Permissions map[string]bool `json:"permissions,omitempty"`
	ExpiresAt   string          `json:"expires_at,omitempty"`
	CreatedAt   string          `json:"created_at"`
}

// Granted lists the permissions the key holds, sorted; nil for an unrestricted key, which holds them all.
func (k APIKey) Granted() []string {
	if k.Permissions == nil {
		return nil
	}
	granted := []string{}
	for name, on := range k.Permissions {
		if on {
			granted = append(granted, name)
		}
	}
	slices.Sort(granted)
	return granted
}

// CreateAPIKey is the body of POST /api-keys. Permissions nil leaves the API's default: the creating key's own.
type CreateAPIKey struct {
	Name        string          `json:"name,omitempty"`
	ClientID    string          `json:"client_id,omitempty"`
	Permissions map[string]bool `json:"permissions,omitempty"`
	ExpiresAt   string          `json:"expires_at,omitempty"`
}

// UpdateAPIKey is the body of PATCH /api-keys/{id}. Permissions replaces the key's grants: every flag it lists is set,
// and the API leaves the rest as they are, so callers list the ones to revoke as false.
type UpdateAPIKey struct {
	Name        *string         `json:"name,omitempty"`
	Permissions map[string]bool `json:"permissions,omitempty"`
}

func apiKeyPath(id string) string { return "/api-keys/" + url.PathEscape(id) }

// CreateAPIKey creates a key in the organization, or with podID or inboxID, scoped to that pod or inbox. A client_id
// already held makes the API refuse with 409 idempotency_conflict rather than return the key, whose secret it no
// longer has: a retry never creates a second key.
func (c *Client) CreateAPIKey(ctx context.Context, podID, inboxID string, body CreateAPIKey) (*APIKey, error) {
	path := "/api-keys"
	switch {
	case inboxID != "":
		path = "/inboxes/" + url.PathEscape(inboxID) + "/api-keys"
	case podID != "":
		path = "/pods/" + url.PathEscape(podID) + "/api-keys"
	}
	var out APIKey
	err := c.Do(ctx, Request{Method: http.MethodPost, Path: path, Body: body, Repeatable: body.ClientID != ""}, &out)
	return &out, err
}

// GetAPIKey reads one key by its api_key_id or client_id, without its secret.
func (c *Client) GetAPIKey(ctx context.Context, id string) (*APIKey, error) {
	var out APIKey
	err := c.Do(ctx, Request{Method: http.MethodGet, Path: apiKeyPath(id)}, &out)
	return &out, err
}

// UpdateAPIKey renames a key or changes its permissions, keeping its secret. Every field sets a value, so a repeat is
// safe.
func (c *Client) UpdateAPIKey(ctx context.Context, id string, body UpdateAPIKey) (*APIKey, error) {
	var out APIKey
	err := c.Do(ctx, Request{Method: http.MethodPatch, Path: apiKeyPath(id), Body: body, Repeatable: true}, &out)
	return &out, err
}

// DeleteAPIKey revokes and deletes a key. One already gone is not an error.
func (c *Client) DeleteAPIKey(ctx context.Context, id string) error {
	err := c.Do(ctx, Request{Method: http.MethodDelete, Path: apiKeyPath(id)}, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}
