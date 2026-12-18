package provider

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const apiKeyAddress = "agentmail_api_key.app"

func apiKeyConfig(api *fakeAPI, body string) string {
	return api.providerConfig() + "resource \"agentmail_api_key\" \"app\" {\n" + body + "\n}\n"
}

// The key's id and secret as the last step left them, to check that an update keeps them.
type apiKeyIdentity struct{ id, secret string }

func (i *apiKeyIdentity) capture() resource.TestCheckFunc {
	return func(s *terraform.State) error {
		attrs := s.RootModule().Resources[apiKeyAddress].Primary.Attributes
		i.id, i.secret = attrs["api_key_id"], attrs["api_key"]
		return nil
	}
}

func (i *apiKeyIdentity) unchanged() resource.TestCheckFunc {
	return func(s *terraform.State) error {
		attrs := s.RootModule().Resources[apiKeyAddress].Primary.Attributes
		if attrs["api_key_id"] != i.id || attrs["api_key"] != i.secret {
			return fmt.Errorf("key replaced or secret lost: id %s -> %s", i.id, attrs["api_key_id"])
		}
		return nil
	}
}

func TestAPIKeyLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	identity := &apiKeyIdentity{}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		CheckDestroy: func(*terraform.State) error {
			if len(api.apiKeys) != 0 {
				return fmt.Errorf("%d keys left after destroy", len(api.apiKeys))
			}
			return nil
		},
		Steps: []resource.TestStep{
			// The secret is in state after create, and the granted permissions read back exactly.
			{
				Config: apiKeyConfig(api, `
  name        = "app"
  permissions = ["inbox_read", "webhook_read"]
  expires_at  = "2030-01-01T00:00:00Z"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr(apiKeyAddress, "api_key", regexp.MustCompile(`^am_us_secret_`)),
					resource.TestCheckResourceAttr(apiKeyAddress, "permissions.#", "2"),
					resource.TestCheckTypeSetElemAttr(apiKeyAddress, "permissions.*", "webhook_read"),
					resource.TestCheckResourceAttr(apiKeyAddress, "expires_at", "2030-01-01T00:00:00Z"),
					resource.TestMatchResourceAttr(apiKeyAddress, "client_id", clientIDPattern),
					resource.TestCheckNoResourceAttr(apiKeyAddress, "pod_id"),
					identity.capture(),
				),
			},
			// Name and permissions change in place: same key, same secret; a dropped permission is revoked.
			{
				Config: apiKeyConfig(api, `
  name        = "app (renamed)"
  permissions = ["inbox_read", "message_read"]
  expires_at  = "2030-01-01T00:00:00Z"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(apiKeyAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					identity.unchanged(),
					func(*terraform.State) error {
						granted := api.APIKey(identity.id).Granted()
						if !slices.Equal(granted, []string{"inbox_read", "message_read"}) {
							return fmt.Errorf("granted = %v", granted)
						}
						return nil
					},
				),
			},
			// Imports by client_id with every attribute but the secret, which the API never returns again.
			{
				ResourceName:            apiKeyAddress,
				ImportState:             true,
				ImportStateIdFunc:       func(s *terraform.State) (string, error) { return api.APIKey(identity.id).ClientID, nil },
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"api_key"},
			},
		},
	})
}

// A key made outside Terraform imports with no change: no secret, and no plan to get one.
func TestAPIKeyImportedPlansNoChange(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					api.mu.Lock()
					api.apiKeys["00000000-0000-4000-8000-00000000c0de"] = &fakeKey
					api.mu.Unlock()
				},
				Config: apiKeyConfig(api, `
  name        = "console key"
  permissions = ["domain_read"]
  expires_at  = "2030-06-01T00:00:00Z"`) + `
import {
  to = agentmail_api_key.app
  id = "00000000-0000-4000-8000-00000000c0de"
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(apiKeyAddress, plancheck.ResourceActionNoop)},
				},
				Check: resource.TestCheckNoResourceAttr(apiKeyAddress, "api_key"),
			},
			{
				Config: apiKeyConfig(api, `
  name        = "console key"
  permissions = ["domain_read"]
  expires_at  = "2030-06-01T00:00:00Z"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// A client_id already in use fails, with the API's explanation, rather than create a second key.
func TestAPIKeyClientIDInUse(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			PreConfig: func() {
				api.mu.Lock()
				api.apiKeys["00000000-0000-4000-8000-00000000c0de"] = &fakeKey
				api.mu.Unlock()
			},
			Config: apiKeyConfig(api, `
  name        = "app"
  client_id   = "console-key"
  permissions = ["inbox_read"]`),
			ExpectError: regexp.MustCompile(`(?s)409.*idempotency_conflict.*already used`),
		}},
	})
}

// An inbox key is created through the inbox's route and keeps its scope as configured.
func TestAPIKeyScopedToInbox(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{
			{
				Config: apiKeyConfig(api, `
  name        = "support agent"
  inbox_id    = "support@example.com"
  permissions = ["message_read", "message_send"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(apiKeyAddress, "inbox_id", "support@example.com"),
					resource.TestCheckNoResourceAttr(apiKeyAddress, "pod_id"),
					func(s *terraform.State) error {
						key := api.APIKey(s.RootModule().Resources[apiKeyAddress].Primary.Attributes["api_key_id"])
						if key.InboxID != "support@example.com" {
							return fmt.Errorf("inbox_id = %q", key.InboxID)
						}
						return nil
					},
				),
			},
			{
				Config: apiKeyConfig(api, `
  name        = "support agent"
  inbox_id    = "support@example.com"
  permissions = ["message_read", "message_send"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAPIKeyRefusesPodAndInboxTogether(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: apiKeyConfig(api, `
  name     = "app"
  pod_id   = "pod-a"
  inbox_id = "support@example.com"`),
			ExpectError: regexp.MustCompile(`Set pod_id or inbox_id, not both`),
		}},
	})
}

// expires_at written another way for the same instant changes nothing; another instant replaces the key.
func TestAPIKeyExpiresAtComparedAsInstants(t *testing.T) {
	api := newFakeAPI(t)
	config := func(expires string) string {
		return apiKeyConfig(api, fmt.Sprintf(`
  name        = "app"
  permissions = ["inbox_read"]
  expires_at  = %q`, expires))
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{
			{Config: config("2030-01-01T00:00:00Z")},
			{
				Config: config("2030-01-01T02:00:00+02:00"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(apiKeyAddress, plancheck.ResourceActionUpdate)},
				},
			},
			{
				Config: config("2031-01-01T00:00:00Z"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(apiKeyAddress, plancheck.ResourceActionDestroyBeforeCreate)},
				},
			},
		},
	})
}
