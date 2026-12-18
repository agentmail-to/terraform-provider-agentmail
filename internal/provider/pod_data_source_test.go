package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

const tenantPodID = "8b0c2b8e-5a4c-4f7e-9d0a-2f6c1e3b7a90"

func addTenantPod(api *fakeAPI) {
	api.addPod(client.Pod{PodID: tenantPodID, Name: "Acme", ClientID: "tenant-acme", CreatedAt: "2026-01-01T00:00:00Z"})
}

// A tenant's pod found by the client_id the application gave it, and a webhook scoped to it.
func TestPodDataSourceByClientID(t *testing.T) {
	api := newFakeAPI(t)
	addTenantPod(api)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
data "agentmail_pod" "acme" {
  client_id = "tenant-acme"
}

resource "agentmail_webhook" "acme" {
  url         = "https://app.example.com/webhooks/acme"
  event_types = ["message.received"]
  pod_ids     = [data.agentmail_pod.acme.pod_id]
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.agentmail_pod.acme", "pod_id", tenantPodID),
				resource.TestCheckResourceAttr("data.agentmail_pod.acme", "name", "Acme"),
				resource.TestCheckResourceAttr("agentmail_webhook.acme", "pod_ids.0", tenantPodID),
			),
		}},
	})
}

func TestPodDataSourceByPodID(t *testing.T) {
	api := newFakeAPI(t)
	addTenantPod(api)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
data "agentmail_pod" "acme" {
  pod_id = "` + tenantPodID + `"
}
`,
			Check: resource.TestCheckResourceAttr("data.agentmail_pod.acme", "client_id", "tenant-acme"),
		}},
	})
}

// A client_id that is another pod's pod_id is not that pod.
func TestPodDataSourceMisses(t *testing.T) {
	api := newFakeAPI(t)
	addTenantPod(api)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{
			{
				Config:      api.providerConfig() + "data \"agentmail_pod\" \"x\" {\n  client_id = \"tenant-unknown\"\n}\n",
				ExpectError: regexp.MustCompile(`404 NotFoundError`),
			},
			{
				Config:      api.providerConfig() + "data \"agentmail_pod\" \"x\" {\n  client_id = \"" + tenantPodID + "\"\n}\n",
				ExpectError: regexp.MustCompile(`no pod with that client_id`),
			},
			{
				Config:      api.providerConfig() + "data \"agentmail_pod\" \"x\" {\n  pod_id = \"a\"\n  client_id = \"b\"\n}\n",
				ExpectError: regexp.MustCompile(`(?s)Invalid Attribute Combination`),
			},
		},
	})
}
