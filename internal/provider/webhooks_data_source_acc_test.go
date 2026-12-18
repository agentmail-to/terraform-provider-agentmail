package provider

import (
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// Against the real API, with TF_ACC=1 and AGENTMAIL_API_KEY set to a test organization's key. It creates a webhook to
// an unused URL, lists it by that URL, and deletes it.
func TestAccWebhooksDataSource(t *testing.T) {
	url := "https://example.com/agentmail-terraform-acc/" + uuid.NewString()[:8]
	webhook := `
resource "agentmail_webhook" "app" {
  url         = "` + url + `"
  event_types = ["message.received"]
}
`
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			if os.Getenv("AGENTMAIL_API_KEY") == "" {
				t.Fatal("AGENTMAIL_API_KEY must be set for acceptance tests")
			}
		},
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: webhook},
			{
				Config: webhook + `
data "agentmail_webhooks" "all" {
  url = "` + url + `"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(webhooksDataAddress, "webhooks.#", "1"),
					resource.TestCheckResourceAttrPair(webhooksDataAddress, "webhooks.0.webhook_id", webhookAddress, "webhook_id"),
					resource.TestCheckResourceAttr(webhooksDataAddress, "webhooks.0.enabled", "true"),
				),
			},
		},
	})
}
