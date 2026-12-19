resource "agentmail_domain" "mail" {
  domain = "mail.example.com"
}

# Publish each record in Route 53, in the same apply: the keys of `records` are known before the domain exists.
resource "aws_route53_record" "agentmail" {
  for_each = agentmail_domain.mail.records

  zone_id = data.aws_route53_zone.example.zone_id
  name    = each.value.fqdn
  type    = each.value.type
  ttl     = 300
  records = [
    each.value.type == "MX" ? "${each.value.priority} ${each.value.value}" :
    # Route 53 takes at most 255 characters per string. A new domain's DKIM value fits in one; a domain from before
    # AgentMail used 1024-bit keys has a longer one, which this splits into strings.
    each.value.type == "TXT" ? join("\"\"", regexall(".{1,255}", each.value.value)) :
    each.value.value
  ]
}

# A send-only domain for one tenant's pod: its existing provider keeps receiving its mail.
resource "agentmail_domain" "tenant" {
  domain          = "notifications.tenant.example"
  pod_id          = "8b0c2b8e-5a4c-4f7e-9d0a-2f6c1e3b7a90"
  inbound_enabled = false
}
