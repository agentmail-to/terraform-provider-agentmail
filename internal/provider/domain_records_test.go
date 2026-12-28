package provider

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

func TestMissingRecord(t *testing.T) {
	for _, name := range []string{"example.com", "mail.eu.example.com"} {
		for _, inbound := range []bool{false, true} {
			for _, wildcard := range []bool{false, true} {
				d := &client.Domain{Domain: name, InboundEnabled: &inbound, SubdomainsEnabled: wildcard}
				records := fakeRecords(d)
				legacy := slices.Clone(records[1:])
				for _, selector := range []string{"c", "a", "b"} {
					legacy = append(legacy, client.DomainRecord{Type: "CNAME", Name: selector + strings.TrimPrefix(records[0].Name, "agentmail"), Value: selector + ".example.net"})
				}
				checkRequiredRecords(t, d, records)
				checkRequiredRecords(t, d, legacy)
			}
		}
	}
}

func checkRequiredRecords(t *testing.T, d *client.Domain, set []client.DomainRecord) {
	t.Helper()
	name := d.Domain
	// Additional records such as tracking must neither invalidate
	// the set nor stand in for a missing required record.
	extra := client.DomainRecord{Type: "CNAME", Name: "track", Value: "tracking.example.net"}
	if key := missingRecord(d, recordsByKey(name, append(slices.Clone(set), extra))); key != "" {
		t.Fatalf("%s: complete records reported missing %s", name, key)
	}
	for i, r := range set {
		partial := slices.Clone(set)
		partial[i] = extra
		if missingRecord(d, recordsByKey(name, partial)) == "" {
			t.Fatalf("%s: accepted records without %s %s", name, r.Type, r.Name)
		}
	}
}

func TestDomainRecordRetries(t *testing.T) {
	api := newFakeAPI(t)
	addConsoleDomain(api, 0)
	c := client.New(api.server.URL, "am_test", "test", client.WithHTTPClient(api.server.Client()))
	const id = "mail.example.com"
	api.mu.Lock()
	api.partialGets = 1
	api.mu.Unlock()
	var waits []time.Duration
	sleep := func(_ context.Context, wait time.Duration) error { waits = append(waits, wait); return nil }
	d, err := getDomainWithRecords(t.Context(), c, sleep, id, nil)
	if err != nil || len(d.Records) != 6 || !slices.Equal(waits, recordsWait[:1]) {
		t.Fatalf("expected complete retry, got %v, waits %v, error %v", d, waits, err)
	}
	api.mu.Lock()
	api.partialGets = 1
	api.mu.Unlock()
	stop := func(context.Context, time.Duration) error { return context.Canceled }
	if _, err := getDomainWithRecords(t.Context(), c, stop, id, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}
