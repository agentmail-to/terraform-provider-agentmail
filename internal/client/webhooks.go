package client

import (
	"context"
	"net/http"
	"net/url"
)

// Webhook is a webhook as the API returns it. Secret is set by get, create, update and rotate, never by list.
type Webhook struct {
	WebhookID   string   `json:"webhook_id"`
	ClientID    string   `json:"client_id,omitempty"`
	URL         string   `json:"url"`
	Description string   `json:"description,omitempty"`
	EventTypes  []string `json:"event_types,omitempty"`
	PodIDs      []string `json:"pod_ids,omitempty"`
	InboxIDs    []string `json:"inbox_ids,omitempty"`
	Enabled     bool     `json:"enabled"`
	Secret      string   `json:"secret,omitempty"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

// CreateWebhook is the body of POST /webhooks.
type CreateWebhook struct {
	URL         string   `json:"url"`
	EventTypes  []string `json:"event_types"`
	ClientID    string   `json:"client_id,omitempty"`
	Description string   `json:"description,omitempty"`
	PodIDs      []string `json:"pod_ids,omitempty"`
	InboxIDs    []string `json:"inbox_ids,omitempty"`
}

// UpdateWebhook is the body of PATCH /webhooks/{id}. A nil field is left as it is. Description is a pointer to a
// pointer so that it can be cleared: a non-nil Description holding nil sends `null`.
type UpdateWebhook struct {
	URL            *string  `json:"url,omitempty"`
	Description    **string `json:"description,omitempty"`
	EventTypes     []string `json:"event_types,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
	AddPodIDs      []string `json:"add_pod_ids,omitempty"`
	RemovePodIDs   []string `json:"remove_pod_ids,omitempty"`
	AddInboxIDs    []string `json:"add_inbox_ids,omitempty"`
	RemoveInboxIDs []string `json:"remove_inbox_ids,omitempty"`
}

// Empty reports whether the update changes nothing.
func (u UpdateWebhook) Empty() bool {
	return u.URL == nil && u.Description == nil && u.EventTypes == nil && u.Enabled == nil &&
		u.AddPodIDs == nil && u.RemovePodIDs == nil && u.AddInboxIDs == nil && u.RemoveInboxIDs == nil
}

func webhookPath(id string) string { return "/webhooks/" + url.PathEscape(id) }

// CreateWebhook creates a webhook in the organization. With a client_id the create is idempotent: a repeat returns
// the webhook already holding it, so it is safe to retry.
func (c *Client) CreateWebhook(ctx context.Context, body CreateWebhook) (*Webhook, error) {
	var out Webhook
	err := c.Do(ctx, Request{
		Method: http.MethodPost, Path: "/webhooks", Body: body, Repeatable: body.ClientID != "",
	}, &out)
	return &out, err
}

// GetWebhook reads one webhook, its signing secret included. A webhook_id or client_id both name it.
func (c *Client) GetWebhook(ctx context.Context, id string) (*Webhook, error) {
	var out Webhook
	err := c.Do(ctx, Request{Method: http.MethodGet, Path: webhookPath(id)}, &out)
	return &out, err
}

// UpdateWebhook changes a webhook in place: it keeps its ID and signing secret. Every field sets a value, and adding
// or removing a pod or inbox already in that state changes nothing, so a repeat is safe.
func (c *Client) UpdateWebhook(ctx context.Context, id string, body UpdateWebhook) (*Webhook, error) {
	var out Webhook
	err := c.Do(ctx, Request{Method: http.MethodPatch, Path: webhookPath(id), Body: body, Repeatable: true}, &out)
	return &out, err
}

// RotateWebhookSecret replaces the signing secret. The previous one also signs deliveries for gracePeriodSeconds (the
// API's 24 hours when nil). idempotencyKey makes a retry return the first attempt's secret instead of rotating again.
func (c *Client) RotateWebhookSecret(ctx context.Context, id string, gracePeriodSeconds *int64, idempotencyKey string) (*Webhook, error) {
	body := map[string]any{}
	if gracePeriodSeconds != nil {
		body["grace_period_seconds"] = *gracePeriodSeconds
	}
	var out Webhook
	err := c.Do(ctx, Request{
		Method:     http.MethodPost,
		Path:       webhookPath(id) + "/rotate-secret",
		Body:       body,
		Headers:    map[string]string{"Idempotency-Key": idempotencyKey},
		Repeatable: true,
	}, &out)
	return &out, err
}

// ListWebhooks lists every webhook in the organization, newest first, following the pages. Listed webhooks carry no
// signing secret.
func (c *Client) ListWebhooks(ctx context.Context) ([]Webhook, error) {
	var all []Webhook
	pageToken := ""
	for {
		path := "/webhooks?limit=100"
		if pageToken != "" {
			path += "&page_token=" + url.QueryEscape(pageToken)
		}
		var page struct {
			Webhooks      []Webhook `json:"webhooks"`
			NextPageToken string    `json:"next_page_token"`
		}
		if err := c.Do(ctx, Request{Method: http.MethodGet, Path: path}, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Webhooks...)
		if page.NextPageToken == "" {
			return all, nil
		}
		pageToken = page.NextPageToken
	}
}

// DeleteWebhook deletes a webhook. One already gone is not an error.
func (c *Client) DeleteWebhook(ctx context.Context, id string) error {
	err := c.Do(ctx, Request{Method: http.MethodDelete, Path: webhookPath(id)}, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}
