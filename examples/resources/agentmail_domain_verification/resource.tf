resource "agentmail_domain" "mail" {
  domain = "mail.example.com"
}

resource "aws_route53_record" "agentmail" {
  for_each = agentmail_domain.mail.records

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

# Waits, after the records exist, until the domain is verified: the domain is ready to use in one apply.
resource "agentmail_domain_verification" "mail" {
  domain_id  = agentmail_domain.mail.domain_id
  depends_on = [aws_route53_record.agentmail]

  timeouts = {
    create = "30m"
  }
}
