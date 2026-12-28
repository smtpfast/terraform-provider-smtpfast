resource "smtpfast_signup_form" "newsletter" {
  name = "Newsletter"
}

resource "smtpfast_topic" "product_updates" {
  name                 = "Product updates"
  default_subscription = "opt_in"
}

# A welcome series: when someone confirms the newsletter form, send a welcome
# email, wait two days, then send tips to those who did not click through.
# Every apply publishes the automation, and it runs from the first apply.
resource "smtpfast_automation" "welcome" {
  name        = "Welcome series"
  description = "Two emails for new subscribers."

  steps = [
    {
      key    = "trigger"
      type   = "trigger"
      config = jsonencode({ type = "form_confirmed", form_id = smtpfast_signup_form.newsletter.id })
    },
    {
      key  = "welcome"
      type = "send_email"
      config = jsonencode({
        subject  = "Welcome to Acme"
        markdown = "Thanks for joining.\n\n[Unsubscribe]({{unsubscribe_url}})"
      })
    },
    {
      key    = "wait"
      type   = "delay"
      config = jsonencode({ duration = "2 days" })
    },
    {
      key    = "clicked"
      type   = "condition"
      config = jsonencode({ type = "email_clicked", step_key = "welcome" })
    },
    {
      key  = "tips"
      type = "send_email"
      config = jsonencode({
        subject  = "Three tips to get started"
        markdown = file("${path.module}/tips.md") # or template_id = smtpfast_template.tips.id
      })
    },
  ]

  connections = [
    { from = "trigger", to = "welcome" },
    { from = "welcome", to = "wait" },
    { from = "wait", to = "clicked" },
    { from = "clicked", to = "tips", type = "condition_not_met" },
  ]

  settings = jsonencode({
    from     = "Acme <hello@mail.example.com>"
    topic_id = smtpfast_topic.product_updates.id
    reentry  = "once"
  })
}

# Built but not running yet: published (so it is checked) and left as a
# draft until someone sets active = true.
resource "smtpfast_automation" "win_back" {
  name   = "Win back"
  active = false

  steps = [
    {
      key    = "trigger"
      type   = "trigger"
      config = jsonencode({ type = "event", event_name = "subscription.cancelled" })
    },
    {
      key    = "wait"
      type   = "delay"
      config = jsonencode({ duration = "14 days" })
    },
    {
      key  = "offer"
      type = "send_email"
      config = jsonencode({
        subject  = "We kept your seat warm"
        markdown = "Come back for 30% off your first month.\n\n[Unsubscribe]({{unsubscribe_url}})"
        from     = "Acme <hello@mail.example.com>"
      })
    },
  ]

  connections = [
    { from = "trigger", to = "wait" },
    { from = "wait", to = "offer" },
  ]
}
