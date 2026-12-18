# The application's key: it reads and sends mail, and nothing else.
resource "agentmail_api_key" "app" {
  name        = "production app"
  permissions = ["inbox_read", "message_read", "message_send", "draft_create", "draft_send"]
}

# The secret is known only to the apply that creates the key: store it from there.
resource "aws_secretsmanager_secret_version" "agentmail_api_key" {
  secret_id     = aws_secretsmanager_secret.agentmail_api_key.id
  secret_string = agentmail_api_key.app.api_key
}

# A key for one support inbox, which expires.
resource "agentmail_api_key" "support_agent" {
  name        = "support agent"
  inbox_id    = agentmail_inbox.support.inbox_id
  permissions = ["message_read", "message_send"]
  expires_at  = "2027-06-30T00:00:00Z"
}
