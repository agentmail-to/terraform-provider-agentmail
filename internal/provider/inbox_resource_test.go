package provider

import (
	"fmt"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

const inboxAddress = "agentmail_inbox.support"

func inboxConfig(api *fakeAPI, settings string) string {
	return api.providerConfig() + `
resource "agentmail_inbox" "support" {
  username = "support"
  domain   = "example.com"
` + settings + `
}
`
}

func fastInboxDeletingWait(t *testing.T) {
	saved := inboxDeletingInterval
	inboxDeletingInterval = time.Millisecond
	t.Cleanup(func() { inboxDeletingInterval = saved })
}

func TestInboxLifecycle(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		CheckDestroy: func(*terraform.State) error {
			if api.Inbox("support@example.com") != nil {
				return fmt.Errorf("inbox left after destroy")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: inboxConfig(api, `
  display_name = "Support"
  signature = {
    text = "The Example team"
    html = "<p>The Example team</p>"
  }
  metadata = {
    team = "support"
    tier = "1"
  }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(inboxAddress, "inbox_id", "support@example.com"),
					resource.TestCheckResourceAttr(inboxAddress, "email", "support@example.com"),
					resource.TestCheckResourceAttr(inboxAddress, "pod_id", fakeDefaultPod),
					resource.TestCheckResourceAttr(inboxAddress, "deactivated", "false"),
					resource.TestCheckResourceAttr(inboxAddress, "signature.html", "<p>The Example team</p>"),
					resource.TestCheckResourceAttr(inboxAddress, "metadata.tier", "1"),
					resource.TestMatchResourceAttr(inboxAddress, "client_id", clientIDPattern),
				),
			},
			// Display name, deactivation, signature and metadata change in place; a removed metadata key is removed.
			{
				Config: inboxConfig(api, `
  display_name = "Example Support"
  deactivated  = true
  signature = {
    text = "The Example support team"
  }
  metadata = {
    team = "help"
  }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(inboxAddress, plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					inbox := api.Inbox("support@example.com")
					if inbox.DisplayName != "Example Support" || !inbox.Deactivated() ||
						inbox.Signature == nil || inbox.Signature.HTML != "" || inbox.Signature.Text != "The Example support team" {
						return fmt.Errorf("inbox not updated: %+v", inbox)
					}
					if len(inbox.Metadata) != 1 || inbox.Metadata["team"] != "help" {
						return fmt.Errorf("metadata = %v, want only team=help", inbox.Metadata)
					}
					return nil
				},
			},
			// Removing the signature from the configuration removes it; reactivating sets the inbox active.
			{
				Config: inboxConfig(api, `
  display_name = "Example Support"
  metadata = {
    team = "help"
  }`),
				Check: func(*terraform.State) error {
					if inbox := api.Inbox("support@example.com"); inbox.Signature != nil || inbox.Deactivated() {
						return fmt.Errorf("signature or deactivation left: %+v", inbox)
					}
					return nil
				},
			},
			{
				ResourceName:      inboxAddress,
				ImportState:       true,
				ImportStateId:     "Support@Example.com",
				ImportStateVerify: true,
			},
		},
	})
}

// Metadata the application keeps on an inbox is left alone when the configuration sets none.
func TestInboxLeavesApplicationMetadataAlone(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{
			{Config: inboxConfig(api, "")},
			{
				PreConfig: func() {
					api.mu.Lock()
					api.inboxes["support@example.com"].Metadata = map[string]any{"tenant": "acme", "seats": float64(12)}
					api.inboxes["support@example.com"].DisplayName = "Renamed by the app"
					api.mu.Unlock()
				},
				Config: inboxConfig(api, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(inboxAddress, "metadata.seats", "12"),
					resource.TestCheckResourceAttr(inboxAddress, "display_name", "Renamed by the app"),
				),
			},
		},
	})
}

// A new username or domain renames the inbox, which keeps its ID and its mail.
func TestInboxNewAddressRenamesInPlace(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{
			{Config: inboxConfig(api, "")},
			{
				Config: api.providerConfig() + `
resource "agentmail_inbox" "support" {
  username = "help"
  domain   = "example.org"
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(inboxAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(inboxAddress, "inbox_id", "support@example.com"),
					resource.TestCheckResourceAttr(inboxAddress, "email", "help@example.org"),
				),
			},
		},
	})
}

// An inbox renamed outside Terraform gets its configured address back, and is not replaced.
func TestInboxRenamedOutsideTerraformIsRenamedBack(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{
			{Config: inboxConfig(api, "")},
			{
				PreConfig: func() {
					api.mu.Lock()
					api.inboxes["support@example.com"].Email = "sales@example.com"
					api.mu.Unlock()
				},
				Config: inboxConfig(api, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(inboxAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(inboxAddress, "email", "support@example.com"),
			},
		},
	})
}

// A client_id that already names an inbox at another address renames that inbox, and leaves the part not set.
func TestInboxAdoptedByClientIDIsRenamed(t *testing.T) {
	api := newFakeAPI(t)
	api.inboxes["old@example.com"] = &client.Inbox{
		InboxID: "old@example.com", Email: "old@example.com", PodID: fakeDefaultPod, ClientID: "support",
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
resource "agentmail_inbox" "support" {
  username  = "support"
  client_id = "support"
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(inboxAddress, "inbox_id", "old@example.com"),
				resource.TestCheckResourceAttr(inboxAddress, "email", "support@example.com"),
			),
		}},
	})
}

// Replacing an inbox at the same address waits for the old one's deletion to finish, then creates the new one.
func TestInboxReplacementAtTheSameAddressWaitsForDeletion(t *testing.T) {
	fastInboxDeletingWait(t)
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{
			{Config: inboxConfig(api, `client_id = "support-v1"`)},
			{
				Config: inboxConfig(api, `client_id = "support-v2"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(inboxAddress, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(inboxAddress, "client_id", "support-v2"),
					func(*terraform.State) error {
						if got := api.Inbox("support@example.com"); got == nil || got.ClientID != "support-v2" {
							return fmt.Errorf("new inbox not created: %+v", got)
						}
						return nil
					},
				),
			},
		},
	})
}

// An inbox deleted outside Terraform, while its deletion still runs or after, is planned for creation.
func TestInboxDeletedOutsideTerraformIsRecreated(t *testing.T) {
	fastInboxDeletingWait(t)
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{
			{Config: inboxConfig(api, "")},
			{
				PreConfig: func() {
					api.mu.Lock()
					delete(api.inboxes, "support@example.com")
					api.inboxDeleting["support@example.com"] = 3
					api.mu.Unlock()
				},
				Config: inboxConfig(api, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(inboxAddress, plancheck.ResourceActionCreate)},
				},
				Check: func(*terraform.State) error {
					if api.Inbox("support@example.com") == nil {
						return fmt.Errorf("inbox not recreated")
					}
					return nil
				},
			},
		},
	})
}

// A pod's inbox is created through the pod's route; a generated username and the default domain are filled in.
func TestInboxInPodWithGeneratedAddress(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
resource "agentmail_inbox" "support" {
  pod_id = "pod-tenant"
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(inboxAddress, "pod_id", "pod-tenant"),
				resource.TestCheckResourceAttr(inboxAddress, "domain", "agentmail.to"),
				resource.TestCheckResourceAttrSet(inboxAddress, "username"),
				resource.TestCheckResourceAttr(inboxAddress, "display_name", "AgentMail"),
			),
		}},
	})
}
