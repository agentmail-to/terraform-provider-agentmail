resource "agentmail_webhook" "app" {
  url         = "https://app.example.com/webhooks/agentmail"
  description = "Production inbound mail"
  event_types = [
    "message.received",
    "message.received.spam",
    "message.received.unauthenticated",
  ]
}

# The signing secret, for the application that verifies deliveries.
resource "aws_secretsmanager_secret_version" "agentmail_webhook_secret" {
  secret_id     = aws_secretsmanager_secret.agentmail_webhook_secret.id
  secret_string = agentmail_webhook.app.secret
}

# A webhook for one tenant's pod only.
resource "agentmail_webhook" "tenant" {
  url         = "https://tenant.example.com/webhooks/agentmail"
  event_types = ["message.received"]
  pod_ids     = ["8b0c2b8e-5a4c-4f7e-9d0a-2f6c1e3b7a90"]
}
