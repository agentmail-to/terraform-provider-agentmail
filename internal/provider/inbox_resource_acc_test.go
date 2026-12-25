package provider

import (
	"fmt"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// Against the real API, with TF_ACC=1 and AGENTMAIL_API_KEY set to a test organization's key. It creates an inbox
// on agentmail.to with a random username and deletes it.
func TestAccInbox(t *testing.T) {
	username := "tf-acc-" + uuid.NewString()[:8]
	configAt := func(username, settings string) string {
		return fmt.Sprintf(`
resource "agentmail_inbox" "support" {
  username = %q
  %s
}
`, username, settings)
	}
	config := func(settings string) string { return configAt(username, settings) }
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
  display_name = "Terraform acceptance test"
  signature = {
    text = "terraform-provider-agentmail"
    html = "<p>terraform-provider-agentmail</p>"
  }
  metadata = {
    purpose = "acceptance-test"
    run     = "1"
  }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(inboxAddress, "email", username+"@agentmail.to"),
					resource.TestCheckResourceAttr(inboxAddress, "domain", "agentmail.to"),
					resource.TestCheckResourceAttr(inboxAddress, "deactivated", "false"),
					resource.TestCheckResourceAttr(inboxAddress, "metadata.run", "1"),
					resource.TestCheckResourceAttr(inboxAddress, "signature.html", "<p>terraform-provider-agentmail</p>"),
					resource.TestCheckResourceAttrSet(inboxAddress, "pod_id"),
				),
			},
			{
				Config: config(`
  display_name = "Terraform acceptance test updated"
  deactivated  = true
  signature = {
    text = "terraform-provider-agentmail"
  }
  metadata = {
    purpose = "acceptance-test"
  }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(inboxAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(inboxAddress, "deactivated", "true"),
					resource.TestCheckNoResourceAttr(inboxAddress, "signature.html"),
					resource.TestCheckNoResourceAttr(inboxAddress, "metadata.run"),
				),
			},
			{
				Config: config(`
  display_name = "Terraform acceptance test updated"
  metadata = {
    purpose = "acceptance-test"
  }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(inboxAddress, "deactivated", "false"),
					resource.TestCheckNoResourceAttr(inboxAddress, "signature.text"),
				),
			},
			// A new username renames the inbox.
			{
				Config: configAt(username+"-renamed", `
  display_name = "Terraform acceptance test updated"
  metadata = {
    purpose = "acceptance-test"
  }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(inboxAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(inboxAddress, "inbox_id", username+"@agentmail.to"),
					resource.TestCheckResourceAttr(inboxAddress, "email", username+"-renamed@agentmail.to"),
				),
			},
			{
				ResourceName:      inboxAddress,
				ImportState:       true,
				ImportStateVerify: true,
			},
			// A new client_id replaces the inbox at the same address: the create waits for the old one's deletion.
			{
				Config: config(`
  client_id    = "` + username + `-v2"
  display_name = "Terraform acceptance test updated"
  metadata = {
    purpose = "acceptance-test"
  }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(inboxAddress, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(inboxAddress, "email", username+"@agentmail.to"),
					resource.TestCheckResourceAttr(inboxAddress, "client_id", username+"-v2"),
				),
			},
		},
	})
}
