# Topics contacts choose on their preference page. Broadcasts and automation
# emails sent under a topic reach only the contacts subscribed to it.
resource "smtpfast_topic" "product_updates" {
  name                 = "Product updates"
  description          = "New features, about once a month."
  default_subscription = "opt_in"
  visibility           = "public"
}

# Nobody gets this one until they opt in, except the contacts subscribed
# today, who are opted in when the topic is created.
resource "smtpfast_topic" "weekly_digest" {
  name                        = "Weekly digest"
  default_subscription        = "opt_out"
  subscribe_existing_contacts = true
}
