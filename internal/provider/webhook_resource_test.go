package provider

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

const webhookAddress = "agentmail_webhook.app"

var clientIDPattern = regexp.MustCompile(`^terraform-[0-9a-f-]{36}$`)

// The webhook's id and secret as the last step left them, to check that an update keeps them.
type webhookIdentity struct{ id, secret string }

func (i *webhookIdentity) capture() resource.TestCheckFunc {
	return func(s *terraform.State) error {
		attrs := s.RootModule().Resources[webhookAddress].Primary.Attributes
		i.id, i.secret = attrs["webhook_id"], attrs["secret"]
		return nil
	}
}

func (i *webhookIdentity) unchanged() resource.TestCheckFunc {
	return func(s *terraform.State) error {
		attrs := s.RootModule().Resources[webhookAddress].Primary.Attributes
		if attrs["webhook_id"] != i.id || attrs["secret"] != i.secret {
			return fmt.Errorf("webhook replaced or secret changed: id %s -> %s", i.id, attrs["webhook_id"])
		}
		return nil
	}
}

func TestWebhookLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	identity := &webhookIdentity{}
	config := func(body string) string {
		return api.providerConfig() + "resource \"agentmail_webhook\" \"app\" {\n" + body + "\n}\n"
	}
	initial := config(`
  url         = "https://App.Example.com/webhooks/agentmail"
  description = "Production inbound mail"
  event_types = ["message.received", "message.received.spam"]
  inbox_ids   = ["Support@example.com"]`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		CheckDestroy: func(*terraform.State) error {
			if api.Count() != 0 {
				return fmt.Errorf("%d webhooks left after destroy", api.Count())
			}
			return nil
		},
		Steps: []resource.TestStep{
			// Created, then planned again with no changes, though the API lowercased the host and the inbox.
			{
				Config: initial,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(webhookAddress, "url", "https://App.Example.com/webhooks/agentmail"),
					resource.TestCheckResourceAttr(webhookAddress, "enabled", "true"),
					resource.TestCheckResourceAttr(webhookAddress, "event_types.#", "2"),
					resource.TestCheckResourceAttrSet(webhookAddress, "secret"),
					resource.TestMatchResourceAttr(webhookAddress, "client_id", clientIDPattern),
					identity.capture(),
				),
			},
			// url, event_types, enabled, description and inbox_ids change in place: same id, same secret.
			{
				Config: config(`
  url         = "https://app.example.com/v2/agentmail"
  event_types = ["message.received", "message.received.unauthenticated"]
  enabled     = false
  inbox_ids   = ["sales@example.com"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					identity.unchanged(),
					resource.TestCheckNoResourceAttr(webhookAddress, "description"),
					checkStored(api, func(w *client.Webhook) error {
						if w.URL != "https://app.example.com/v2/agentmail" || w.Enabled || w.Description != "" ||
							!slices.Equal(w.InboxIDs, []string{"sales@example.com"}) ||
							!slices.Contains(w.EventTypes, "message.received.unauthenticated") {
							return fmt.Errorf("stored webhook not updated: %+v", w)
						}
						return nil
					}),
				),
			},
			// Changes made in the console show as drift, and apply undoes them in place.
			{
				PreConfig: func() {
					api.Change(identity.id, func(w *client.Webhook) {
						w.Enabled = true
						w.EventTypes = []string{"message.received"}
					})
				},
				Config: config(`
  url         = "https://app.example.com/v2/agentmail"
  event_types = ["message.received", "message.received.unauthenticated"]
  enabled     = false
  inbox_ids   = ["sales@example.com"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					identity.unchanged(),
					checkStored(api, func(w *client.Webhook) error {
						if w.Enabled || len(w.EventTypes) != 2 {
							return fmt.Errorf("drift not undone: %+v", w)
						}
						return nil
					}),
				),
			},
			// A new rotate_secret_trigger rotates the secret and keeps the webhook.
			{
				Config: config(`
  url                   = "https://app.example.com/v2/agentmail"
  event_types           = ["message.received", "message.received.unauthenticated"]
  enabled               = false
  inbox_ids             = ["sales@example.com"]
  rotate_secret_trigger = "2026-12"`),
				Check: func(s *terraform.State) error {
					attrs := s.RootModule().Resources[webhookAddress].Primary.Attributes
					if attrs["webhook_id"] != identity.id || attrs["secret"] == identity.secret || attrs["secret"] == "" {
						return fmt.Errorf("rotation: id %s, secret %q (was %q)", attrs["webhook_id"], attrs["secret"], identity.secret)
					}
					if stored := api.Webhook(identity.id); stored.Secret != attrs["secret"] {
						return fmt.Errorf("state secret %q, API secret %q", attrs["secret"], stored.Secret)
					}
					return nil
				},
			},
			// Imports by webhook_id with the same attributes, secret included.
			{
				ResourceName:            webhookAddress,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"rotate_secret_trigger"},
			},
		},
	})
}

// A create with the client_id of a webhook made outside Terraform adopts it and brings it to the configuration.
func TestWebhookAdoptsByClientID(t *testing.T) {
	api := newFakeAPI(t)
	api.mu.Lock()
	api.webhooks["ep_console"] = &client.Webhook{
		WebhookID: "ep_console", ClientID: "existing-hook", URL: "https://old.example.com/", Description: "old",
		EventTypes: []string{"message.sent"}, Enabled: false, Secret: "whsec_console",
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}
	api.mu.Unlock()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
resource "agentmail_webhook" "app" {
  client_id   = "existing-hook"
  url         = "https://app.example.com/hook"
  event_types = ["message.received"]
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(webhookAddress, "webhook_id", "ep_console"),
				resource.TestCheckResourceAttr(webhookAddress, "secret", "whsec_console"),
				checkStored(api, func(w *client.Webhook) error {
					if w.URL != "https://app.example.com/hook" || !w.Enabled || w.Description != "" ||
						!slices.Equal(w.EventTypes, []string{"message.received"}) {
						return fmt.Errorf("adopted webhook not updated: %+v", w)
					}
					if api.Count() != 1 {
						return fmt.Errorf("%d webhooks, want the adopted one only", api.Count())
					}
					return nil
				}),
			),
		}},
	})
}

func TestWebhookRemovedOutsideTerraformIsRecreated(t *testing.T) {
	api := newFakeAPI(t)
	config := api.providerConfig() + `
resource "agentmail_webhook" "app" {
  url         = "https://app.example.com/hook"
  event_types = ["message.received"]
}
`
	var firstID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(s *terraform.State) error {
					firstID = s.RootModule().Resources[webhookAddress].Primary.Attributes["webhook_id"]
					return nil
				},
			},
			{
				PreConfig: func() { deleteStored(api, firstID) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAddress, plancheck.ResourceActionCreate)},
				},
				Check: func(s *terraform.State) error {
					if id := s.RootModule().Resources[webhookAddress].Primary.Attributes["webhook_id"]; id == firstID {
						return fmt.Errorf("expected a new webhook, got %s again", id)
					}
					return nil
				},
			},
		},
	})
}

func checkStored(api *fakeAPI, check func(*client.Webhook) error) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		id := s.RootModule().Resources[webhookAddress].Primary.Attributes["webhook_id"]
		stored := api.Webhook(id)
		if stored == nil {
			return fmt.Errorf("webhook %s not stored", id)
		}
		return check(stored)
	}
}

func deleteStored(api *fakeAPI, id string) {
	api.mu.Lock()
	defer api.mu.Unlock()
	delete(api.webhooks, id)
}
