output "runtime_role_arn" {
  description = "Predetermined ARN of the runtime execution role."
  value       = local.runtime_role_arn
}

output "scheduler_role_arn" {
  description = "Predetermined ARN of the scheduler invocation role."
  value       = local.scheduler_role_arn
}

output "runtime_role_name" {
  description = "Name of the runtime execution role."
  value       = aws_iam_role.runtime.name
}

output "scheduler_role_name" {
  description = "Name of the scheduler invocation role."
  value       = aws_iam_role.scheduler.name
}
