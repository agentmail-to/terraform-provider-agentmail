package provider

import (
	"fmt"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// Against the real API, with TF_ACC=1 and AGENTMAIL_API_KEY set to a test organization's key. It registers a random
// subdomain of example.com, which it never verifies, and deletes it.
func TestAccDomain(t *testing.T) {
	name := fmt.Sprintf("tf-acc-%s.example.com", uuid.NewString()[:8])
	config := func(settings string) string {
		return fmt.Sprintf(`
resource "agentmail_domain" "mail" {
  domain = %q
  %s
}

resource "terraform_data" "dns" {
  count = length(agentmail_domain.mail.records)
  input = values(agentmail_domain.mail.records)[count.index].fqdn
}
`, name, settings)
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
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(domainAddress, "domain_id", name),
					resource.TestCheckResourceAttr(domainAddress, "records.%", "5"),
					resource.TestCheckResourceAttr(domainAddress, "records.dkim.type", "TXT"),
					resource.TestCheckResourceAttr(domainAddress, "records.dkim.fqdn", "agentmail._domainkey."+name),
					resource.TestCheckResourceAttr(domainAddress, "records.inbound_mx.fqdn", name),
					resource.TestCheckResourceAttr(domainAddress, "records.inbound_mx.priority", "10"),
					resource.TestCheckResourceAttr(domainAddress, "records.dmarc.fqdn", "_dmarc."+name),
				),
			},
			{
				Config: config("feedback_enabled = false\n  subdomains_enabled = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(domainAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(domainAddress, "feedback_enabled", "false"),
					resource.TestCheckResourceAttr(domainAddress, "records.%", "6"),
					resource.TestCheckResourceAttr(domainAddress, "records.subdomain_mx.fqdn", "*."+name),
				),
			},
			{
				ResourceName:      domainAddress,
				ImportState:       true,
				ImportStateId:     name,
				ImportStateVerify: true,
			},
		},
	})
}
