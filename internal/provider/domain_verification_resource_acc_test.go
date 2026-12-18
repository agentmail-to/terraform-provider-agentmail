package provider

import (
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// Against the real API, with TF_ACC=1, AGENTMAIL_API_KEY, and AGENTMAIL_TEST_VERIFIED_DOMAIN naming a domain of the
// test organization that is already verified. It only reads that domain: a verified domain is not asked to verify
// again, and deleting the resource changes nothing.
func TestAccDomainVerification(t *testing.T) {
	domain := os.Getenv("AGENTMAIL_TEST_VERIFIED_DOMAIN")
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			if os.Getenv("AGENTMAIL_API_KEY") == "" || domain == "" {
				t.Skip("AGENTMAIL_API_KEY and AGENTMAIL_TEST_VERIFIED_DOMAIN must be set")
			}
		},
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
resource "agentmail_domain_verification" "mail" {
  domain_id = "` + domain + `"
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(verificationAddress, "status", "VERIFIED"),
				resource.TestCheckResourceAttr(verificationAddress, "id", domain),
			),
		}},
	})
}
