# A domain another configuration manages, whose DNS records this one publishes.
data "agentmail_domain" "mail" {
  domain = "mail.example.com"
}

resource "aws_route53_record" "agentmail" {
  for_each = data.agentmail_domain.mail.records

  zone_id = data.aws_route53_zone.example.zone_id
  name    = each.value.fqdn
  type    = each.value.type
  ttl     = 300
  records = [
    each.value.type == "MX" ? "${each.value.priority} ${each.value.value}" :
    each.value.type == "TXT" ? join("\"\"", regexall(".{1,255}", each.value.value)) :
    each.value.value
  ]
}
