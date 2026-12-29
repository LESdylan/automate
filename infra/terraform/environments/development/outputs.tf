output "table_name" {
  description = "Name of the single table."
  value       = module.dynamodb.table_name
}

output "table_arn" {
  description = "Predetermined ARN of the single table."
  value       = local.table_arn
}

output "function_name" {
  description = "Name of the discovery function."
  value       = module.lambda.function_name
}

output "function_arn" {
  description = "Predetermined ARN of the discovery function."
  value       = module.lambda.function_arn
}

output "schedule_name" {
  description = "Name of the single schedule."
  value       = module.scheduler.schedule_name
}

output "schedule_arn" {
  description = "Predetermined ARN of the single schedule."
  value       = module.scheduler.schedule_arn
}

output "log_group_name" {
  description = "Name of the dedicated log group."
  value       = module.observability.log_group_name
}

output "runtime_role_arn" {
  description = "ARN of the runtime execution role."
  value       = module.iam.runtime_role_arn
}

output "scheduler_role_arn" {
  description = "ARN of the scheduler invocation role."
  value       = module.iam.scheduler_role_arn
}

output "oidc_provider_arn" {
  description = "ARN of the GitHub OIDC provider."
  value       = module.github_oidc.provider_arn
}

output "deployment_role_arn" {
  description = "ARN of the deployment role."
  value       = module.github_oidc.deployment_role_arn
}

output "plan_role_arn" {
  description = "ARN of the read-only plan role."
  value       = module.github_oidc.plan_role_arn
}

output "cost_budget_name" {
  description = "Name of the cost budget."
  value       = module.budgets.cost_budget_name
}

output "usage_budget_name" {
  description = "Name of the usage budget."
  value       = module.budgets.usage_budget_name
}
