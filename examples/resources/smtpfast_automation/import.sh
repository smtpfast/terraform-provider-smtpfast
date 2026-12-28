# Import by automation id. Where the configuration writes a step or the
# settings differently from how SMTPfast stores them (for example without a
# default SMTPfast adds), the first apply writes and publishes them once.
terraform import smtpfast_automation.welcome aut_abc123
