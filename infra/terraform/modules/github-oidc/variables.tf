variable "create_provider" {
  description = "When true create the GitHub OIDC provider. When false reference existing_provider_arn."
  type        = bool
  default     = true
}

variable "existing_provider_arn" {
  description = "ARN of an already existing GitHub OIDC provider, used when create_provider is false."
  type        = string
  default     = ""
}

variable "issuer" {
  description = "Approved OIDC issuer URL."
  type        = string
  default     = "https://token.actions.githubusercontent.com"
}

variable "audience" {
  description = "Approved OIDC audience."
  type        = string
  default     = "sts.amazonaws.com"
}

variable "repository" {
  description = "The only GitHub repository allowed to assume these roles, in owner/name form."
  type        = string
  default     = "univers42/jobRadar42"
}

variable "environment" {
  description = "GitHub environment required for the deployment role. The plan role is not environment-scoped."
  type        = string
  default     = "production"
}

variable "partition" {
  description = "AWS partition, for example aws. A variable, never a data source."
  type        = string
  default     = "aws"
}

variable "account_id" {
  description = "AWS account ID. A variable, never a data source."
  type        = string
}

variable "deployment_role_name" {
  description = "Predetermined name of the deployment role."
  type        = string
}

variable "plan_role_name" {
  description = "Predetermined name of the read-only plan role."
  type        = string
}

variable "deployment_policy" {
  description = "Reviewed JSON permission policy for the deployment role. Supplied by the environment, no wildcard actions or resources."
  type        = string
}

variable "plan_policy" {
  description = "Reviewed read-only JSON permission policy for the plan role. Supplied by the environment, no wildcard actions or resources."
  type        = string
}
