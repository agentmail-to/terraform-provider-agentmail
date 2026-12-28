package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

const domainAddress = "agentmail_domain.mail"

// A domain and, in the same configuration, one resource per DNS record: the plan only works if the records are
// known, by key or by count, before the domain exists. The apply steps use count: the test library's state checks
// cannot hold for_each instances, so for_each is planned in a plan-only step (forEachConfig).
func domainConfig(api *fakeAPI, settings string) string {
	return api.providerConfig() + `
resource "agentmail_domain" "mail" {
  domain = "mail.example.com"
` + settings + `
}

locals {
  record_keys = sort(keys(agentmail_domain.mail.records))
}

resource "terraform_data" "dns" {
  count = length(local.record_keys)
  input = {
    key   = local.record_keys[count.index]
    name  = agentmail_domain.mail.records[local.record_keys[count.index]].fqdn
    value = agentmail_domain.mail.records[local.record_keys[count.index]].value
  }
}
`
}

// The example from the requirements, for_each over records keyed by type and name, in the apply that creates the
// domain.
func forEachConfig(api *fakeAPI) string {
	return api.providerConfig() + `
resource "agentmail_domain" "mail" {
  domain = "mail.example.com"
}

resource "terraform_data" "dns" {
  for_each = agentmail_domain.mail.records
  input = {
    name  = each.value.fqdn
    type  = each.value.type
    value = each.value.type == "MX" ? "${each.value.priority} ${each.value.value}" : each.value.value
  }
}
`
}

func TestDomainLifecycle(t *testing.T) {
	shortenRecordsWait(t)
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		CheckDestroy: func(*terraform.State) error {
			if api.Domain("mail.example.com") != nil {
				return fmt.Errorf("domain left after destroy")
			}
			return nil
		},
		Steps: []resource.TestStep{
			// for_each over the records plans before the domain exists.
			{
				Config:             forEachConfig(api),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{
						expectAction(`terraform_data.dns["dkim"]`, plancheck.ResourceActionCreate),
						expectAction(`terraform_data.dns["inbound_mx"]`, plancheck.ResourceActionCreate),
					},
				},
			},
			// Created together with its DNS records' consumers, in one apply.
			{
				Config: domainConfig(api, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(domainAddress, "domain_id", "mail.example.com"),
					resource.TestCheckResourceAttr(domainAddress, "status", "PENDING"),
					resource.TestCheckResourceAttr(domainAddress, "feedback_enabled", "true"),
					resource.TestCheckResourceAttr(domainAddress, "inbound_enabled", "true"),
					resource.TestCheckResourceAttr(domainAddress, "subdomains_enabled", "false"),
					resource.TestCheckResourceAttr(domainAddress, "records.%", "5"),
					resource.TestCheckResourceAttr(domainAddress, "records.dkim.type", "TXT"),
					resource.TestCheckResourceAttr(domainAddress, "records.dkim.name", "agentmail._domainkey.mail"),
					resource.TestCheckResourceAttr(domainAddress, "records.dkim.fqdn", "agentmail._domainkey.mail.example.com"),
					resource.TestCheckResourceAttr(domainAddress, "records.inbound_mx.name", "mail"),
					resource.TestCheckResourceAttr(domainAddress, "records.inbound_mx.fqdn", "mail.example.com"),
					resource.TestCheckResourceAttr(domainAddress, "records.inbound_mx.priority", "10"),
					resource.TestCheckResourceAttr(domainAddress, "records.feedback_mx.fqdn", "mail.mail.example.com"),
					resource.TestCheckResourceAttr(domainAddress, "records.spf.fqdn", "mail.mail.example.com"),
					resource.TestCheckResourceAttr(domainAddress, "records.dmarc.fqdn", "_dmarc.mail.example.com"),
					resource.TestCheckNoResourceAttr(domainAddress, "records.dmarc.priority"),
					resource.TestCheckResourceAttr("terraform_data.dns.0", "input.key", "dkim"),
					resource.TestCheckResourceAttr("terraform_data.dns.3", "input.key", "inbound_mx"),
					resource.TestCheckResourceAttr("terraform_data.dns.3", "input.name", "mail.example.com"),
					resource.TestCheckResourceAttr("terraform_data.dns.3", "input.value", "inbound-smtp.us-east-1.amazonaws.com"),
					resource.TestMatchResourceAttr(domainAddress, "client_id", clientIDPattern),
				),
			},
			// feedback_enabled changes in place, records unchanged.
			{
				Config: domainConfig(api, "feedback_enabled = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(domainAddress, plancheck.ResourceActionUpdate),
						expectAction(`terraform_data.dns[0]`, plancheck.ResourceActionNoop),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(domainAddress, "feedback_enabled", "false"),
					func(*terraform.State) error {
						if api.Domain("mail.example.com").FeedbackEnabled {
							return fmt.Errorf("feedback_enabled not updated")
						}
						return nil
					},
				),
			},
			// Subdomains on and inbound off: the wildcard MX is added and the inbound MX removed, in the same apply.
			{
				Config: domainConfig(api, "feedback_enabled = false\n  subdomains_enabled = true\n  inbound_enabled = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(domainAddress, plancheck.ResourceActionUpdate),
						// Sorted keys become dkim, dmarc, feedback_mx, spf, subdomain_mx: inbound_mx's slot 3 now holds spf.
						expectAction(`terraform_data.dns[3]`, plancheck.ResourceActionUpdate),
						expectAction(`terraform_data.dns[4]`, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(domainAddress, "records.%", "5"),
					resource.TestCheckResourceAttr(domainAddress, "records.subdomain_mx.fqdn", "*.mail.example.com"),
					resource.TestCheckNoResourceAttr(domainAddress, "records.inbound_mx.fqdn"),
				),
			},
			// The API leaves records out when its DNS check times out: refresh keeps the last ones, so nothing changes.
			{
				PreConfig: func() { api.mu.Lock(); api.recordlessGets["mail.example.com"] = 1; api.mu.Unlock() },
				Config:    domainConfig(api, "feedback_enabled = false\n  subdomains_enabled = true\n  inbound_enabled = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:      domainAddress,
				ImportState:       true,
				ImportStateId:     "mail.example.com",
				ImportStateVerify: true,
			},
			// Inboxes on the domain: the API refuses the delete, and Terraform says why.
			{
				PreConfig:   func() { api.mu.Lock(); api.domainInboxes["mail.example.com"] = true; api.mu.Unlock() },
				Config:      api.providerConfig(),
				ExpectError: regexp.MustCompile(`still has inboxes`),
			},
			{
				PreConfig: func() { api.mu.Lock(); delete(api.domainInboxes, "mail.example.com"); api.mu.Unlock() },
				Config:    api.providerConfig(),
			},
		},
	})
}

// A create with the client_id of a domain made outside Terraform adopts it, waits for records the API was slow to
// list, and brings its settings to the configuration.
func TestDomainAdoptsByClientIDAndWaitsForRecords(t *testing.T) {
	shortenRecordsWait(t)
	api := newFakeAPI(t)
	off := false
	api.mu.Lock()
	api.domains["example.org"] = &client.Domain{
		DomainID: "example.org", Domain: "example.org", ClientID: "mail-domain", Status: "VERIFIED",
		FeedbackEnabled: true, InboundEnabled: &off, CreatedAt: "2026-01-01T00:00:00Z",
	}
	api.recordlessGets["example.org"] = 2
	api.mu.Unlock()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
resource "agentmail_domain" "mail" {
  domain    = "example.org"
  client_id = "mail-domain"
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(domainAddress, "inbound_enabled", "true"),
				resource.TestCheckResourceAttr(domainAddress, "status", "VERIFIED"),
				resource.TestCheckResourceAttr(domainAddress, "records.inbound_mx.name", "@"),
				resource.TestCheckResourceAttr(domainAddress, "records.inbound_mx.fqdn", "example.org"),
				func(*terraform.State) error {
					if !api.Domain("example.org").ReceivesMail() {
						return fmt.Errorf("adopted domain not updated")
					}
					return nil
				},
			),
		}},
	})
}

// A domain made outside Terraform, without a client_id, imports with no change, then updates in place.
func TestDomainImportedWithoutClientIDUpdatesInPlace(t *testing.T) {
	api := newFakeAPI(t)
	api.mu.Lock()
	api.domains["example.net"] = &client.Domain{
		DomainID: "example.net", Domain: "example.net", Status: "VERIFIED", FeedbackEnabled: true,
		CreatedAt: "2026-01-01T00:00:00Z",
	}
	api.mu.Unlock()
	config := func(feedback bool) string {
		return api.providerConfig() + fmt.Sprintf(`
import {
  to = agentmail_domain.mail
  id = "example.net"
}

resource "agentmail_domain" "mail" {
  domain           = "example.net"
  feedback_enabled = %t
}
`, feedback)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{
			{
				Config: config(true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(domainAddress, plancheck.ResourceActionNoop)},
				},
			},
			{
				Config: config(false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(domainAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(domainAddress, "feedback_enabled", "false"),
			},
		},
	})
}

// A pod's domain is created through the pod's route, and changing the pod replaces it.
func TestDomainInPod(t *testing.T) {
	api := newFakeAPI(t)
	config := func(pod string) string {
		return api.providerConfig() + fmt.Sprintf(`
resource "agentmail_domain" "mail" {
  domain = "tenant.example.com"
  pod_id = %q
}
`, pod)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{
			{
				Config: config("pod-a"),
				Check: func(*terraform.State) error {
					if got := api.Domain("tenant.example.com").PodID; got != "pod-a" {
						return fmt.Errorf("pod_id = %q", got)
					}
					return nil
				},
			},
			{
				Config: config("pod-b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(domainAddress, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.TestCheckResourceAttr(domainAddress, "pod_id", "pod-b"),
			},
		},
	})
}

func TestDomainRefusesUpperCase(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config:      api.providerConfig() + "resource \"agentmail_domain\" \"mail\" {\n  domain = \"Mail.Example.com\"\n}\n",
			ExpectError: regexp.MustCompile(`must be a domain name in lower case`),
		}},
	})
}

// expectAction checks the planned action of one resource instance by its full address, a for_each one included.
type expectedAction struct {
	address string
	action  plancheck.ResourceActionType
}

func expectAction(address string, action plancheck.ResourceActionType) plancheck.PlanCheck {
	return expectedAction{address: address, action: action}
}

func (e expectedAction) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	for _, change := range req.Plan.ResourceChanges {
		if change.Address != e.address {
			continue
		}
		actions := map[plancheck.ResourceActionType][]string{
			plancheck.ResourceActionNoop:    {"no-op"},
			plancheck.ResourceActionCreate:  {"create"},
			plancheck.ResourceActionDestroy: {"delete"},
			plancheck.ResourceActionUpdate:  {"update"},
		}[e.action]
		got := make([]string, len(change.Change.Actions))
		for i, a := range change.Change.Actions {
			got[i] = string(a)
		}
		if !slices.Equal(got, actions) {
			resp.Error = fmt.Errorf("%s: planned %v, expected %v", e.address, got, actions)
		}
		return
	}
	resp.Error = fmt.Errorf("%s is not in the plan", e.address)
}

func shortenRecordsWait(t *testing.T) {
	saved := recordsWait
	recordsWait = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { recordsWait = saved })
}

// An import starts with just an ID. An omitted record list must not become
// an empty map: for_each would remove every existing DNS resource.
func TestDomainImportRejectsMissingRecords(t *testing.T) {
	shortenRecordsWait(t)
	api := newFakeAPI(t)
	addConsoleDomain(api, 20)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
resource "agentmail_domain" "mail" {
  domain = "mail.example.com"
  subdomains_enabled = true
}
import {
  to = agentmail_domain.mail
  id = "mail.example.com"
}
`,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile("without its DNS records"),
		}},
	})
}
