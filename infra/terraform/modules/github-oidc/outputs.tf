output "provider_arn" {
  description = "ARN of the GitHub OIDC provider, created or referenced."
  value       = local.provider_arn
}

output "deployment_role_arn" {
  description = "Predetermined ARN of the deployment role."
  value       = local.deployment_role_arn
}

output "plan_role_arn" {
  description = "Predetermined ARN of the read-only plan role."
  value       = local.plan_role_arn
}
