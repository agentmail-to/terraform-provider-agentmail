package provider

import (
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// Against the real API, with TF_ACC=1, AGENTMAIL_API_KEY and AGENTMAIL_TEST_VERIFIED_DOMAIN, a domain of the test
// organization. It only reads it.
func TestAccDomainDataSource(t *testing.T) {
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
data "agentmail_domain" "mail" {
  domain = "` + domain + `"
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(domainDataAddress, "domain_id", domain),
				resource.TestCheckResourceAttr(domainDataAddress, "status", "VERIFIED"),
				resource.TestCheckResourceAttr(domainDataAddress, "records.dmarc.fqdn", "_dmarc."+domain),
				resource.TestCheckResourceAttrSet(domainDataAddress, "records.dkim.value"),
			),
		}},
	})
}
