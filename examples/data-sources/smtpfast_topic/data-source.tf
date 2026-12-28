# Look a topic up by name, for example one created in the dashboard...
data "smtpfast_topic" "product_updates" {
  name = "Product updates"
}

# ...or by id.
data "smtpfast_topic" "by_id" {
  id = "top_abc123"
}

output "product_updates_topic_id" {
  value = data.smtpfast_topic.product_updates.id
}
