package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

// Inbox is an inbox as the API returns it. Its inbox_id is the address it was created with; a rename changes its email.
type Inbox struct {
	InboxID     string          `json:"inbox_id"`
	Email       string          `json:"email"`
	PodID       string          `json:"pod_id"`
	DisplayName string          `json:"display_name,omitempty"`
	ClientID    string          `json:"client_id,omitempty"`
	Status      string          `json:"status,omitempty"`
	Signature   *InboxSignature `json:"signature,omitempty"`
	Metadata    map[string]any  `json:"metadata,omitempty"`
	CreatedAt   string          `json:"created_at"`
	UpdatedAt   string          `json:"updated_at"`
}

// InboxSignature is added to every message the inbox sends.
type InboxSignature struct {
	Text string `json:"text"`
	HTML string `json:"html,omitempty"`
}

// Deactivated reports whether the inbox has stopped sending and receiving. `inactive`, which AgentMail sets on an
// inbox unused for 30 days, still sends and receives.
func (i Inbox) Deactivated() bool { return i.Status == "deactivated" }

// CreateInbox is the body of POST /inboxes.
type CreateInbox struct {
	Username    string          `json:"username,omitempty"`
	Domain      string          `json:"domain,omitempty"`
	DisplayName string          `json:"display_name,omitempty"`
	ClientID    string          `json:"client_id,omitempty"`
	Status      string          `json:"status,omitempty"`
	Signature   *InboxSignature `json:"signature,omitempty"`
	Metadata    map[string]any  `json:"metadata,omitempty"`
}

// UpdateInbox is the body of PATCH /inboxes/{id}. A nil field is left as it is. Signature and Metadata are pointers
// to pointers so they can be cleared with null; a metadata key set to nil is removed and the others are merged. A new
// Email renames the inbox, which keeps the old address as an alias.
type UpdateInbox struct {
	Email       *string          `json:"email,omitempty"`
	DisplayName *string          `json:"display_name,omitempty"`
	Status      *string          `json:"status,omitempty"`
	Signature   **InboxSignature `json:"signature,omitempty"`
	Metadata    *map[string]any  `json:"metadata,omitempty"`
}

// Empty reports whether the update changes nothing; the API refuses an empty one.
func (u UpdateInbox) Empty() bool {
	return u.Email == nil && u.DisplayName == nil && u.Status == nil && u.Signature == nil && u.Metadata == nil
}

func inboxPath(id string) string { return "/inboxes/" + url.PathEscape(id) }

// IsDeleting reports whether err is the API's 409 for an inbox being deleted.
func IsDeleting(err error) bool {
	var apiErr *Error
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict && apiErr.Code == "resource_deleting"
}

// CreateInbox creates an inbox in the organization's default pod or, with podID, in that pod. With a client_id the
// create is idempotent: a repeat returns the inbox already holding it.
func (c *Client) CreateInbox(ctx context.Context, podID string, body CreateInbox) (*Inbox, error) {
	path := "/inboxes"
	if podID != "" {
		path = "/pods/" + url.PathEscape(podID) + "/inboxes"
	}
	var out Inbox
	err := c.Do(ctx, Request{Method: http.MethodPost, Path: path, Body: body, Repeatable: body.ClientID != ""}, &out)
	return &out, err
}

// GetInbox reads one inbox by its address.
func (c *Client) GetInbox(ctx context.Context, id string) (*Inbox, error) {
	var out Inbox
	err := c.Do(ctx, Request{Method: http.MethodGet, Path: inboxPath(id)}, &out)
	return &out, err
}

// UpdateInbox changes an inbox. Every field sets a value, so a repeat is safe.
func (c *Client) UpdateInbox(ctx context.Context, id string, body UpdateInbox) (*Inbox, error) {
	var out Inbox
	err := c.Do(ctx, Request{Method: http.MethodPatch, Path: inboxPath(id), Body: body, Repeatable: true}, &out)
	return &out, err
}

// DeleteInbox starts deleting an inbox and its mail, which finishes in the background. One already gone or being
// deleted is not an error.
func (c *Client) DeleteInbox(ctx context.Context, id string) error {
	err := c.Do(ctx, Request{Method: http.MethodDelete, Path: inboxPath(id)}, nil)
	if IsNotFound(err) || IsDeleting(err) {
		return nil
	}
	return err
}
