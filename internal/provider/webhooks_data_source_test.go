package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

const webhooksDataAddress = "data.agentmail_webhooks.all"

func addWebhooks(api *fakeAPI, count int) {
	api.mu.Lock()
	defer api.mu.Unlock()
	for i := 1; i <= count; i++ {
		id := fmt.Sprintf("ep_%02d", i)
		api.webhooks[id] = &client.Webhook{
			WebhookID: id, URL: fmt.Sprintf("https://app%d.example.com/hook", i%2), EventTypes: []string{"message.received"},
			Enabled: i != 3, Secret: "whsec_" + id, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
		}
	}
	api.webhooks["ep_01"].ClientID = "first"
	api.webhooks["ep_01"].PodIDs = []string{"8b0c2b8e-5a4c-4f7e-9d0a-2f6c1e3b7a90"}
}

// Every webhook across the API's pages, newest first, without secrets; and the disabled ones found with a for.
func TestWebhooksDataSourceListsEveryPage(t *testing.T) {
	api := newFakeAPI(t)
	addWebhooks(api, 5)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
data "agentmail_webhooks" "all" {}

output "disabled" {
  value = join(",", [for w in data.agentmail_webhooks.all.webhooks : w.webhook_id if !w.enabled])
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(webhooksDataAddress, "webhooks.#", "5"),
				resource.TestCheckResourceAttr(webhooksDataAddress, "webhooks.0.webhook_id", "ep_05"),
				resource.TestCheckResourceAttr(webhooksDataAddress, "webhooks.4.client_id", "first"),
				resource.TestCheckResourceAttr(webhooksDataAddress, "webhooks.4.pod_ids.0", "8b0c2b8e-5a4c-4f7e-9d0a-2f6c1e3b7a90"),
				resource.TestCheckResourceAttr(webhooksDataAddress, "webhooks.3.inbox_ids.#", "0"),
				resource.TestCheckNoResourceAttr(webhooksDataAddress, "webhooks.0.secret"),
				resource.TestCheckOutput("disabled", "ep_03"),
			),
		}},
	})
}

// The url filter compares URLs as the API normalizes them.
func TestWebhooksDataSourceFiltersByURL(t *testing.T) {
	api := newFakeAPI(t)
	addWebhooks(api, 5)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
data "agentmail_webhooks" "all" {
  url = "https://APP1.example.com/hook"
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(webhooksDataAddress, "webhooks.#", "3"),
				resource.TestCheckResourceAttr(webhooksDataAddress, "webhooks.0.webhook_id", "ep_05"),
			),
		}},
	})
}

func TestWebhooksDataSourceEmpty(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + "data \"agentmail_webhooks\" \"all\" {}\n",
			Check:  resource.TestCheckResourceAttr(webhooksDataAddress, "webhooks.#", "0"),
		}},
	})
}
