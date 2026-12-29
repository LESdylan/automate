resource "aws_scheduler_schedule" "this" {
  name                = var.schedule_name
  group_name          = "default"
  schedule_expression = "rate(1 minute)"
  state               = var.enabled ? "ENABLED" : "DISABLED"

  flexible_time_window {
    mode = "OFF"
  }

  target {
    arn      = var.function_arn
    role_arn = var.invoke_role_arn

    retry_policy {
      maximum_retry_attempts = 0
    }
  }
}
