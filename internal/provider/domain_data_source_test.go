package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

const domainDataAddress = "data.agentmail_domain.mail"

func addConsoleDomain(api *fakeAPI, recordlessGets int) {
	api.mu.Lock()
	defer api.mu.Unlock()
	api.domains["mail.example.com"] = &client.Domain{
		DomainID: "mail.example.com", Domain: "mail.example.com", ClientID: "console-domain", Status: "VERIFIED",
		FeedbackEnabled: true, SubdomainsEnabled: true, CreatedAt: "2026-01-01T00:00:00Z",
	}
	api.recordlessGets["mail.example.com"] = recordlessGets
}

const domainDataConfig = `
data "agentmail_domain" "mail" {
  domain = "mail.example.com"
}
`

// A domain another configuration manages, read with its records keyed as the resource keys them, after the API's DNS
// check was slow to list them.
func TestDomainDataSource(t *testing.T) {
	shortenRecordsWait(t)
	api := newFakeAPI(t)
	addConsoleDomain(api, 2)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config: api.providerConfig() + domainDataConfig,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(domainDataAddress, "domain_id", "mail.example.com"),
				resource.TestCheckResourceAttr(domainDataAddress, "status", "VERIFIED"),
				resource.TestCheckResourceAttr(domainDataAddress, "client_id", "console-domain"),
				resource.TestCheckResourceAttr(domainDataAddress, "subdomains_enabled", "true"),
				resource.TestCheckResourceAttr(domainDataAddress, "records.%", "6"),
				resource.TestCheckResourceAttr(domainDataAddress, "records.dkim.fqdn", "agentmail._domainkey.mail.example.com"),
				resource.TestCheckResourceAttr(domainDataAddress, "records.subdomain_mx.fqdn", "*.mail.example.com"),
				resource.TestCheckNoResourceAttr(domainDataAddress, "pod_id"),
			),
		}},
	})
}

// Records still missing fail the read rather than come back empty, which would plan to delete every DNS record.
func TestDomainDataSourceWithoutRecordsFails(t *testing.T) {
	shortenRecordsWait(t)
	api := newFakeAPI(t)
	addConsoleDomain(api, 10)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config:      api.providerConfig() + domainDataConfig,
			ExpectError: regexp.MustCompile(`without its DNS records`),
		}},
	})
}

func TestDomainDataSourceNotFound(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config:      api.providerConfig() + domainDataConfig,
			ExpectError: regexp.MustCompile(`404 NotFoundError`),
		}},
	})
}

func TestDomainDataSourceRejectsPartialRecords(t *testing.T) {
	shortenRecordsWait(t)
	api := newFakeAPI(t)
	addConsoleDomain(api, 0)
	api.mu.Lock()
	api.partialGets = 4
	api.mu.Unlock()
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: api.factories(),
		Steps: []resource.TestStep{{
			Config:      api.providerConfig() + domainDataConfig,
			ExpectError: regexp.MustCompile("incomplete DNS records"),
		}},
	})
}
