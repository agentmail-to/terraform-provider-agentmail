package client

import (
	"context"
	"net/http"
	"net/url"
)

// Pod is a pod as the API returns it.
type Pod struct {
	PodID     string `json:"pod_id"`
	Name      string `json:"name"`
	ClientID  string `json:"client_id,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// GetPod reads one pod by its pod_id or its client_id: the API tries the ID first.
func (c *Client) GetPod(ctx context.Context, id string) (*Pod, error) {
	var out Pod
	err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/pods/" + url.PathEscape(id)}, &out)
	return &out, err
}
