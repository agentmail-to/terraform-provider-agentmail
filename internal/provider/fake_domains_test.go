package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

// The fake's registrable domain: the last two labels, which is right for the names the tests use.
func fakeApex(domain string) string {
	labels := strings.Split(domain, ".")
	return strings.Join(labels[len(labels)-2:], ".")
}

// The records the API lists for a domain it signs DKIM for itself (BYODKIM, selector "agentmail"), named relative to
// the registrable domain as the API names them.
func fakeRecords(d *client.Domain) []client.DomainRecord {
	relative := func(fqdn string) string {
		apex := fakeApex(d.Domain)
		if fqdn == apex {
			return "@"
		}
		return strings.TrimSuffix(fqdn, "."+apex)
	}
	ten := int64(10)
	records := []client.DomainRecord{
		{Type: "TXT", Name: relative("agentmail._domainkey." + d.Domain), Value: "v=DKIM1; k=rsa; p=KEY-" + d.Domain, Status: "MISSING"},
	}
	if d.ReceivesMail() {
		records = append(records, client.DomainRecord{Type: "MX", Name: relative(d.Domain), Value: "inbound-smtp.us-east-1.amazonaws.com", Priority: &ten, Status: "MISSING"})
	}
	records = append(records,
		client.DomainRecord{Type: "MX", Name: relative("mail." + d.Domain), Value: "feedback-smtp.us-east-1.amazonses.com", Priority: &ten, Status: "MISSING"},
		client.DomainRecord{Type: "TXT", Name: relative("mail." + d.Domain), Value: "v=spf1 include:amazonses.com -all", Status: "MISSING"},
		client.DomainRecord{Type: "TXT", Name: relative("_dmarc." + d.Domain), Value: "v=DMARC1; p=reject", Status: "MISSING"},
	)
	if d.SubdomainsEnabled {
		records = append(records, client.DomainRecord{Type: "MX", Name: relative("*." + d.Domain), Value: "inbound-smtp.us-east-1.amazonaws.com", Priority: &ten, Status: "MISSING"})
	}
	return records
}

// Domain returns a copy of the stored domain, without records.
func (f *fakeAPI) Domain(name string) *client.Domain {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d, ok := f.domains[name]; ok {
		copied := *d
		return &copied
	}
	return nil
}

// Handles the domain routes; false for any other path.
func (f *fakeAPI) handleDomain(w http.ResponseWriter, r *http.Request, path, now string) bool {
	podID := ""
	if strings.HasPrefix(path, "/pods/") {
		rest := strings.TrimPrefix(path, "/pods/")
		var ok bool
		podID, path, ok = strings.Cut(rest, "/")
		if !ok {
			return false
		}
		path = "/" + path
	}
	if path != "/domains" && !strings.HasPrefix(path, "/domains/") {
		return false
	}
	withRecords := func(d *client.Domain) client.Domain {
		copied := *d
		copied.Records = fakeRecords(d)
		return copied
	}

	if r.Method == http.MethodPost && path == "/domains" {
		var body client.CreateDomain
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, d := range f.domains {
			if body.ClientID != "" && d.ClientID == body.ClientID {
				writeJSON(w, http.StatusOK, d) // A retry by client_id answers without records, as the API does.
				return true
			}
		}
		if _, taken := f.domains[body.Domain]; taken {
			writeJSON(w, http.StatusForbidden, map[string]string{"name": "AlreadyExistsError", "message": "Domain already exists"})
			return true
		}
		d := &client.Domain{
			DomainID: body.Domain, Domain: body.Domain, PodID: podID, ClientID: body.ClientID, Status: "PENDING",
			FeedbackEnabled: body.FeedbackEnabled == nil || *body.FeedbackEnabled, InboundEnabled: body.InboundEnabled,
			SubdomainsEnabled: body.SubdomainsEnabled != nil && *body.SubdomainsEnabled, CreatedAt: now, UpdatedAt: now,
		}
		f.domains[d.Domain] = d
		writeJSON(w, http.StatusOK, withRecords(d))
		return true
	}

	id, action, _ := strings.Cut(strings.TrimPrefix(path, "/domains/"), "/")
	d, ok := f.domains[id]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"name": "NotFoundError", "message": "Domain not found"})
		return true
	}
	switch {
	case r.Method == http.MethodGet && action == "":
		// After a verify call the domain verifies, at once or after verifiesAfterGets more gets; -1 never.
		if f.verifyCalls[id] > 0 && d.Status != "VERIFIED" {
			left, counted := f.verifiesAfterGets[id]
			switch {
			case !counted || left == 0:
				d.Status = "VERIFIED"
			case left > 0:
				f.verifiesAfterGets[id] = left - 1
			}
		}
		if f.recordlessGets[id] > 0 {
			f.recordlessGets[id]--
			writeJSON(w, http.StatusOK, d)
			return true
		}
		if f.partialGets > 0 {
			f.partialGets--
			partial := withRecords(d)
			partial.Records = partial.Records[:1]
			writeJSON(w, http.StatusOK, partial)
			return true
		}
		writeJSON(w, http.StatusOK, withRecords(d))
	case r.Method == http.MethodPatch && action == "":
		var body client.UpdateDomain
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Empty() {
			writeJSON(w, http.StatusBadRequest, map[string]string{"name": "ValidationError", "message": "empty update"})
			return true
		}
		if body.FeedbackEnabled != nil {
			d.FeedbackEnabled = *body.FeedbackEnabled
		}
		if body.InboundEnabled != nil {
			d.InboundEnabled = body.InboundEnabled
		}
		if body.SubdomainsEnabled != nil {
			d.SubdomainsEnabled = *body.SubdomainsEnabled
		}
		d.UpdatedAt = now
		writeJSON(w, http.StatusOK, withRecords(d))
	case r.Method == http.MethodPost && action == "verify":
		f.verifyCalls[id]++
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodDelete && action == "":
		if f.domainInboxes[id] {
			writeJSON(w, http.StatusConflict, map[string]string{
				"name": "CannotDeleteError", "code": "cannot_delete",
				"message": fmt.Sprintf("Cannot delete Domain: %s still has inboxes, such as agent@%s", id, id),
			})
			return true
		}
		delete(f.domains, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"name": "NotFoundError"})
	}
	return true
}
