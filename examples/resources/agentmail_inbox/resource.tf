resource "agentmail_inbox" "support" {
  username     = "support"
  domain       = agentmail_domain.mail.domain
  display_name = "Example Support"

  signature = {
    text = "The Example support team"
    html = "<p>The Example support team</p>"
  }

  metadata = {
    team = "support"
  }

  # An inbox on a custom domain needs the domain verified first.
  depends_on = [agentmail_domain_verification.mail]
}
