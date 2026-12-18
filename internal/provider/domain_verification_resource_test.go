package provider

import (
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

const verificationAddress = "agentmail_domain_verification.mail"

func fastVerificationPolls(t *testing.T) {
	poll, retry := verificationPollInterval, verificationRetryInterval
	verificationPollInterval, verificationRetryInterval = 10*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { verificationPollInterval, verificationRetryInterval = poll, retry })
}

// The requirements' flow in one apply: the domain, its DNS records, then the wait until it verifies.
func TestDomainVerificationWaitsUntilVerified(t *testing.T) {
	fastVerificationPolls(t)
	shortenRecordsWait(t)
	api := newFakeAPI(t)
	api.mu.Lock()
	api.verifiesAfterGets["mail.example.com"] = 3
	api.mu.Unlock()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
resource "agentmail_domain" "mail" {
  domain = "mail.example.com"
}

resource "terraform_data" "dns" {
  count = length(agentmail_domain.mail.records)
  input = values(agentmail_domain.mail.records)[count.index].fqdn
}

resource "agentmail_domain_verification" "mail" {
  domain_id  = agentmail_domain.mail.domain_id
  depends_on = [terraform_data.dns]
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(verificationAddress, "status", "VERIFIED"),
				resource.TestCheckResourceAttr(verificationAddress, "id", "mail.example.com"),
				func(*terraform.State) error {
					if api.verifyCalls["mail.example.com"] < 1 {
						return fmt.Errorf("verify was never called")
					}
					return nil
				},
			),
		}},
	})
}

// A domain already verified is not asked to verify again.
func TestDomainVerificationOfAVerifiedDomainAsksNothing(t *testing.T) {
	api := newFakeAPI(t)
	api.mu.Lock()
	api.domains["example.org"] = &client.Domain{DomainID: "example.org", Domain: "example.org", Status: "VERIFIED", FeedbackEnabled: true}
	api.mu.Unlock()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
resource "agentmail_domain_verification" "mail" {
  domain_id = "example.org"
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(verificationAddress, "status", "VERIFIED"),
				func(*terraform.State) error {
					if n := api.verifyCalls["example.org"]; n != 0 {
						return fmt.Errorf("verify called %d times", n)
					}
					return nil
				},
			),
		}},
	})
}

// A domain that does not verify in time fails with the records still missing, and asked again in the meantime.
func TestDomainVerificationTimesOutNamingMissingRecords(t *testing.T) {
	fastVerificationPolls(t)
	api := newFakeAPI(t)
	api.mu.Lock()
	api.domains["example.net"] = &client.Domain{DomainID: "example.net", Domain: "example.net", Status: "PENDING", Reason: "dns_records_missing", FeedbackEnabled: true}
	api.verifiesAfterGets["example.net"] = -1
	api.mu.Unlock()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + `
resource "agentmail_domain_verification" "mail" {
  domain_id = "example.net"
  timeouts = {
    create = "1s"
  }
}
`,
			ExpectError: regexp.MustCompile(`(?s)not verified within 1s.*example.net is PENDING \(dns_records_missing\).*MX @: MISSING`),
		}},
		CheckDestroy: func(*terraform.State) error {
			if n := api.verifyCalls["example.net"]; n < 2 {
				return fmt.Errorf("verify asked %d times in 1s, want it asked again", n)
			}
			return nil
		},
	})
}
