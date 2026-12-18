package provider

import (
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Against the real API, with TF_ACC=1 and AGENTMAIL_API_KEY set to a test organization's key (AGENTMAIL_BASE_URL
// optional). It creates and deletes a webhook pointing at example.com, which receives nothing.
func TestAccWebhook(t *testing.T) {
	identity := &webhookIdentity{}
	config := func(body string) string {
		return "resource \"agentmail_webhook\" \"app\" {\n" + body + "\n}\n"
	}
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			if os.Getenv("AGENTMAIL_API_KEY") == "" {
				t.Fatal("AGENTMAIL_API_KEY must be set for acceptance tests")
			}
		},
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(`
  url         = "https://example.com/agentmail-terraform-acc"
  description = "terraform-provider-agentmail acceptance test"
  event_types = ["message.received"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(webhookAddress, "secret"),
					resource.TestCheckResourceAttr(webhookAddress, "enabled", "true"),
					identity.capture(),
				),
			},
			{
				Config: config(`
  url         = "https://example.com/agentmail-terraform-acc/v2"
  event_types = ["message.received", "message.sent"]
  enabled     = false`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					identity.unchanged(),
					resource.TestCheckResourceAttr(webhookAddress, "enabled", "false"),
					resource.TestCheckNoResourceAttr(webhookAddress, "description"),
				),
			},
			{
				Config: config(`
  url                   = "https://example.com/agentmail-terraform-acc/v2"
  event_types           = ["message.received", "message.sent"]
  enabled               = false
  rotate_secret_trigger = "1"
  secret_rotation_grace_period_seconds = 0`),
				Check: func(s *terraform.State) error {
					attrs := s.RootModule().Resources[webhookAddress].Primary.Attributes
					if attrs["webhook_id"] != identity.id || attrs["secret"] == "" || attrs["secret"] == identity.secret {
						return fmt.Errorf("rotation should keep the webhook and change its secret")
					}
					return nil
				},
			},
			{
				ResourceName:            webhookAddress,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"rotate_secret_trigger", "secret_rotation_grace_period_seconds"},
			},
		},
	})
}
