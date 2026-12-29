output "schedule_name" {
  description = "Name of the single schedule."
  value       = aws_scheduler_schedule.this.name
}

output "schedule_arn" {
  description = "Predetermined ARN of the single schedule."
  value       = var.schedule_arn
}
