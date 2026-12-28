package provider

import (
	"context"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

// A domain's DNS records are a map keyed by what each record is for, so that the keys are known before the domain
// exists and a `for_each` over them works in the same apply that creates it. A new domain's records follow from its
// settings alone: DKIM, the feedback MX, SPF and DMARC always, the inbound MX unless inbound mail is off, and the
// wildcard MX when subdomains are on. Their values (the DKIM public key, the region's mail servers) are known after.
const (
	recordDKIM        = "dkim"
	recordInboundMX   = "inbound_mx"
	recordFeedbackMX  = "feedback_mx"
	recordSPF         = "spf"
	recordDMARC       = "dmarc"
	recordSubdomainMX = "subdomain_mx"
)

var recordAttrTypes = map[string]attr.Type{
	"type":     types.StringType,
	"name":     types.StringType,
	"fqdn":     types.StringType,
	"value":    types.StringType,
	"priority": types.Int64Type,
}

var recordObjectType = types.ObjectType{AttrTypes: recordAttrTypes}

// The keys a domain with these settings has. Domains made before AgentMail signed DKIM itself have three DKIM CNAMEs
// instead of one TXT record; they come from state, never from here.
func plannedRecordKeys(inbound, subdomains bool) []string {
	keys := []string{recordDKIM, recordFeedbackMX, recordSPF, recordDMARC}
	if inbound {
		keys = append(keys, recordInboundMX)
	}
	if subdomains {
		keys = append(keys, recordSubdomainMX)
	}
	return keys
}

// The API's records as the map, keyed by what each is for. A record no key fits, which only a setting this resource
// does not manage adds (open tracking), is keyed by its type and name.
func recordsByKey(domain string, records []client.DomainRecord) map[string]client.DomainRecord {
	apex := registrableDomain(domain, records)
	byKey := map[string]client.DomainRecord{}
	var legacyDKIM []client.DomainRecord
	for _, record := range records {
		fqdn := recordFQDN(record.Name, apex)
		switch {
		case strings.HasSuffix(fqdn, "._domainkey."+domain) && record.Type == "CNAME":
			legacyDKIM = append(legacyDKIM, record)
		case strings.HasSuffix(fqdn, "._domainkey."+domain):
			byKey[recordDKIM] = record
		case record.Type == "MX" && fqdn == domain:
			byKey[recordInboundMX] = record
		case record.Type == "MX" && fqdn == "*."+domain:
			byKey[recordSubdomainMX] = record
		case record.Type == "MX" && fqdn == "mail."+domain:
			byKey[recordFeedbackMX] = record
		case record.Type == "TXT" && fqdn == "mail."+domain:
			byKey[recordSPF] = record
		case record.Type == "TXT" && fqdn == "_dmarc."+domain:
			byKey[recordDMARC] = record
		default:
			byKey[strings.ToLower(record.Type)+"_"+strings.NewReplacer(".", "_", "*", "wildcard", "@", "apex").Replace(record.Name)] = record
		}
	}
	slices.SortFunc(legacyDKIM, func(a, b client.DomainRecord) int { return strings.Compare(a.Name, b.Name) })
	for i, record := range legacyDKIM {
		byKey[recordDKIM+"_"+string(rune('1'+i))] = record
	}
	return byKey
}

// The registrable domain the API's record names are relative to. The DMARC record is always `_dmarc.<domain>`, so its
// relative name gives it away: `_dmarc.mail` for mail.example.com means names are relative to example.com.
func registrableDomain(domain string, records []client.DomainRecord) string {
	full := "_dmarc." + domain
	for _, record := range records {
		if record.Type == "TXT" && strings.HasPrefix(record.Name, "_dmarc") && strings.HasPrefix(full, record.Name+".") {
			return strings.TrimPrefix(full, record.Name+".")
		}
	}
	return domain
}

func recordFQDN(name, apex string) string {
	if name == "@" || name == "" {
		return apex
	}
	return name + "." + apex
}

func recordsValue(domain string, records []client.DomainRecord, diags *diag.Diagnostics) types.Map {
	apex := registrableDomain(domain, records)
	elements := map[string]attr.Value{}
	for key, record := range recordsByKey(domain, records) {
		priority := types.Int64Null()
		if record.Priority != nil {
			priority = types.Int64Value(*record.Priority)
		}
		object, d := types.ObjectValue(recordAttrTypes, map[string]attr.Value{
			"type":     types.StringValue(record.Type),
			"name":     types.StringValue(record.Name),
			"fqdn":     types.StringValue(recordFQDN(record.Name, apex)),
			"value":    types.StringValue(record.Value),
			"priority": priority,
		})
		diags.Append(d...)
		elements[key] = object
	}
	value, d := types.MapValue(recordObjectType, elements)
	diags.Append(d...)
	return value
}

// The records a plan promises: every key known, each value from prior where it has one and unknown where it does not.
func plannedRecords(ctx context.Context, keys []string, prior types.Map, diags *diag.Diagnostics) types.Map {
	held := map[string]types.Object{}
	if !prior.IsNull() && !prior.IsUnknown() {
		diags.Append(prior.ElementsAs(ctx, &held, false)...)
	}
	elements := map[string]attr.Value{}
	for _, key := range keys {
		if value, ok := held[key]; ok {
			elements[key] = value
		} else {
			elements[key] = types.ObjectUnknown(recordAttrTypes)
		}
	}
	value, d := types.MapValue(recordObjectType, elements)
	diags.Append(d...)
	return value
}

// The keys prior holds, with the inbound and wildcard MX added or removed for the planned settings. DKIM keys are kept
// as they are, so a domain with three legacy DKIM CNAMEs keeps them.
func updatedRecordKeys(prior types.Map, inbound, subdomains bool) []string {
	var keys []string
	for key := range prior.Elements() {
		if key != recordInboundMX && key != recordSubdomainMX {
			keys = append(keys, key)
		}
	}
	if inbound {
		keys = append(keys, recordInboundMX)
	}
	if subdomains {
		keys = append(keys, recordSubdomainMX)
	}
	return keys
}

// A partial list is not safe for for_each. In particular, losing DMARC
// changes the apex inferred for every other record on a subdomain.
func missingRecord[T any](domain *client.Domain, records map[string]T) string {
	for _, key := range plannedRecordKeys(domain.ReceivesMail(), domain.SubdomainsEnabled) {
		if _, ok := records[key]; ok {
			continue
		}
		if key == recordDKIM {
			_, one := records["dkim_1"]
			_, two := records["dkim_2"]
			_, three := records["dkim_3"]
			if one && two && three {
				continue
			}
		}
		return key
	}
	return ""
}
