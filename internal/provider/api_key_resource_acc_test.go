package provider

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Against the real API, with TF_ACC=1 and AGENTMAIL_API_KEY set to a test organization's key, which needs the
// permissions granted here. It creates a key that expires in a day, changes it in place and deletes it.
func TestAccAPIKey(t *testing.T) {
	expires := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second).Format(time.RFC3339)
	identity := &apiKeyIdentity{}
	config := func(name, permissions string) string {
		return fmt.Sprintf(`
resource "agentmail_api_key" "app" {
  name        = %q
  permissions = %s
  expires_at  = %q
}
`, name, permissions, expires)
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
				Config: config("terraform acceptance test", `["inbox_read", "webhook_read"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(apiKeyAddress, "api_key"),
					resource.TestCheckResourceAttr(apiKeyAddress, "permissions.#", "2"),
					resource.TestCheckResourceAttr(apiKeyAddress, "expires_at", expires),
					identity.capture(),
				),
			},
			{
				Config: config("terraform acceptance test renamed", `["inbox_read", "domain_read"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(apiKeyAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					identity.unchanged(),
					resource.TestCheckResourceAttr(apiKeyAddress, "permissions.#", "2"),
					resource.TestCheckTypeSetElemAttr(apiKeyAddress, "permissions.*", "domain_read"),
				),
			},
			{
				ResourceName: apiKeyAddress,
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return s.RootModule().Resources[apiKeyAddress].Primary.Attributes["client_id"], nil
				},
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"api_key"},
			},
		},
	})
}
