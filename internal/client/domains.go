package client

import (
	"context"
	"net/http"
	"net/url"
)

// Domain is a domain as the API returns it. Records are present on get, absent on list and on a create retried by
// client_id, and may be absent on get when the live DNS check times out.
type Domain struct {
	DomainID          string         `json:"domain_id"`
	Domain            string         `json:"domain"`
	PodID             string         `json:"pod_id,omitempty"`
	ClientID          string         `json:"client_id,omitempty"`
	Status            string         `json:"status"`
	Reason            string         `json:"reason,omitempty"`
	FeedbackEnabled   bool           `json:"feedback_enabled"`
	InboundEnabled    *bool          `json:"inbound_enabled,omitempty"`
	SubdomainsEnabled bool           `json:"subdomains_enabled"`
	TrackingEnabled   bool           `json:"tracking_enabled"`
	Records           []DomainRecord `json:"records,omitempty"`
	CreatedAt         string         `json:"created_at"`
	UpdatedAt         string         `json:"updated_at"`
}

// DomainRecord is one DNS record the domain needs. Name is relative to the registrable domain: "@" for the
// registrable domain itself.
type DomainRecord struct {
	Type     string `json:"type"`
	Name     string `json:"name"`
	Value    string `json:"value"`
	Status   string `json:"status,omitempty"`
	Priority *int64 `json:"priority,omitempty"`
}

// ReceivesMail reports whether the domain receives email: domains from before inbound_enabled existed do.
func (d Domain) ReceivesMail() bool { return d.InboundEnabled == nil || *d.InboundEnabled }

// CreateDomain is the body of POST /domains.
type CreateDomain struct {
	Domain            string `json:"domain"`
	ClientID          string `json:"client_id,omitempty"`
	FeedbackEnabled   *bool  `json:"feedback_enabled,omitempty"`
	InboundEnabled    *bool  `json:"inbound_enabled,omitempty"`
	SubdomainsEnabled *bool  `json:"subdomains_enabled,omitempty"`
}

// UpdateDomain is the body of PATCH /domains/{id}. A nil field is left as it is.
type UpdateDomain struct {
	FeedbackEnabled   *bool `json:"feedback_enabled,omitempty"`
	InboundEnabled    *bool `json:"inbound_enabled,omitempty"`
	SubdomainsEnabled *bool `json:"subdomains_enabled,omitempty"`
}

// Empty reports whether the update changes nothing; the API refuses an empty one.
func (u UpdateDomain) Empty() bool {
	return u.FeedbackEnabled == nil && u.InboundEnabled == nil && u.SubdomainsEnabled == nil
}

func domainPath(id string) string { return "/domains/" + url.PathEscape(id) }

// CreateDomain registers a domain, in the organization or, with podID, in that pod. With a client_id the create is
// idempotent: a repeat returns the domain already holding it, without its records.
func (c *Client) CreateDomain(ctx context.Context, podID string, body CreateDomain) (*Domain, error) {
	path := "/domains"
	if podID != "" {
		path = "/pods/" + url.PathEscape(podID) + "/domains"
	}
	var out Domain
	err := c.Do(ctx, Request{Method: http.MethodPost, Path: path, Body: body, Repeatable: body.ClientID != ""}, &out)
	return &out, err
}

// GetDomain reads one domain with its records and live verification status. Its ID is the domain name.
func (c *Client) GetDomain(ctx context.Context, id string) (*Domain, error) {
	var out Domain
	err := c.Do(ctx, Request{Method: http.MethodGet, Path: domainPath(id)}, &out)
	return &out, err
}

// UpdateDomain changes a domain's settings. Every field sets a value, so a repeat is safe.
func (c *Client) UpdateDomain(ctx context.Context, id string, body UpdateDomain) (*Domain, error) {
	var out Domain
	err := c.Do(ctx, Request{Method: http.MethodPatch, Path: domainPath(id), Body: body, Repeatable: true}, &out)
	return &out, err
}

// VerifyDomain asks AgentMail to check the domain's DNS records and configure sending. A repeat is safe.
func (c *Client) VerifyDomain(ctx context.Context, id string) error {
	return c.Do(ctx, Request{Method: http.MethodPost, Path: domainPath(id) + "/verify", Repeatable: true}, nil)
}

// DeleteDomain deletes a domain. One already gone is not an error. The API refuses, with a 409, a domain that inboxes
// still use.
func (c *Client) DeleteDomain(ctx context.Context, id string) error {
	err := c.Do(ctx, Request{Method: http.MethodDelete, Path: domainPath(id)}, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}
