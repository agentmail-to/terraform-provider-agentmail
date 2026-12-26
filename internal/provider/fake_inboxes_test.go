package provider

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

const fakeDefaultPod = "pod-default"

// Inbox returns a copy of the stored inbox at address.
func (f *fakeAPI) Inbox(address string) *client.Inbox {
	f.mu.Lock()
	defer f.mu.Unlock()
	if inbox, ok := f.inboxes[address]; ok {
		copied := *inbox
		return &copied
	}
	return nil
}

func deletingInbox(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, map[string]string{
		"name": "DeletingError", "code": "resource_deleting", "message": "Inbox is being deleted",
	})
}

// Handles the inbox routes; false for any other path. A deleted inbox's address answers resource_deleting for
// inboxDeleting more requests, as the API does while it purges the inbox in the background.
func (f *fakeAPI) handleInbox(w http.ResponseWriter, r *http.Request, path, now string) bool {
	podID := fakeDefaultPod
	if strings.HasPrefix(path, "/pods/") {
		rest := strings.TrimPrefix(path, "/pods/")
		pod, after, ok := strings.Cut(rest, "/")
		if !ok || !strings.HasPrefix(after, "inboxes") {
			return false
		}
		podID, path = pod, "/"+after
	}
	if path != "/inboxes" && !strings.HasPrefix(path, "/inboxes/") {
		return false
	}

	if r.Method == http.MethodPost && path == "/inboxes" {
		var body client.CreateInbox
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, inbox := range f.inboxes {
			if body.ClientID != "" && inbox.ClientID == body.ClientID {
				writeJSON(w, http.StatusOK, inbox)
				return true
			}
		}
		username, domain := body.Username, body.Domain
		if username == "" {
			f.next++
			username = "generated" + string(rune('a'+f.next))
		}
		if domain == "" {
			domain = "agentmail.to"
		}
		address := strings.ToLower(username + "@" + domain)
		if f.inboxDeleting[address] > 0 {
			f.inboxDeleting[address]--
			deletingInbox(w)
			return true
		}
		if _, taken := f.inboxes[address]; taken {
			writeJSON(w, http.StatusForbidden, map[string]string{"name": "AlreadyExistsError", "message": "Inbox already exists"})
			return true
		}
		displayName := body.DisplayName
		if displayName == "" {
			displayName = "AgentMail"
		}
		inbox := &client.Inbox{
			InboxID: address, Email: address, PodID: podID, DisplayName: displayName, ClientID: body.ClientID,
			Status: body.Status, Signature: body.Signature, Metadata: body.Metadata, CreatedAt: now, UpdatedAt: now,
		}
		f.inboxes[address] = inbox
		writeJSON(w, http.StatusOK, inbox)
		return true
	}

	id := strings.ToLower(strings.TrimPrefix(path, "/inboxes/"))
	if f.inboxDeleting[id] > 0 {
		f.inboxDeleting[id]--
		deletingInbox(w)
		return true
	}
	inbox, ok := f.inboxes[id]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"name": "NotFoundError", "message": "Inbox not found"})
		return true
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, inbox)
	case http.MethodPatch:
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"name": "ValidationError", "message": "empty update"})
			return true
		}
		for key, raw := range body {
			switch key {
			case "display_name":
				_ = json.Unmarshal(raw, &inbox.DisplayName)
			case "email":
				_ = json.Unmarshal(raw, &inbox.Email)
			case "status":
				var status string
				_ = json.Unmarshal(raw, &status)
				inbox.Status = ""
				if status == "deactivated" {
					inbox.Status = status
				}
			case "signature":
				inbox.Signature = nil
				_ = json.Unmarshal(raw, &inbox.Signature)
			case "metadata":
				var patch map[string]any
				_ = json.Unmarshal(raw, &patch)
				if patch == nil {
					inbox.Metadata = nil
					break
				}
				if inbox.Metadata == nil {
					inbox.Metadata = map[string]any{}
				}
				for k, v := range patch {
					if v == nil {
						delete(inbox.Metadata, k)
					} else {
						inbox.Metadata[k] = v
					}
				}
			default:
				writeJSON(w, http.StatusBadRequest, map[string]string{"name": "ValidationError", "message": "unknown field " + key})
				return true
			}
		}
		inbox.UpdatedAt = now
		writeJSON(w, http.StatusOK, inbox)
	case http.MethodDelete:
		delete(f.inboxes, id)
		f.inboxDeleting[id] = 2
		w.WriteHeader(http.StatusAccepted)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"name": "NotFoundError"})
	}
	return true
}
