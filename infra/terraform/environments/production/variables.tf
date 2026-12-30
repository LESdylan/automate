variable "offline" {
  description = "When true the provider skips credential, account, metadata and Region checks so plan runs without any AWS network access."
  type        = bool
  default     = false
}

variable "region" {
  description = "Target Region. A variable, never a data source. Verify it against the account before apply."
  type        = string
  default     = "us-east-1"
}

variable "account_id" {
  description = "Target account ID. A variable, never a data source."
  type        = string

  validation {
    condition     = can(regex("^[0-9]{12}$", var.account_id))
    error_message = "account_id must be a 12 digit AWS account ID."
  }
}

variable "partition" {
  description = "AWS partition, for example aws. A variable, never a data source."
  type        = string
  default     = "aws"
}

variable "name_prefix" {
  description = "Reviewed prefix used to derive every resource name in this environment."
  type        = string
}

variable "table_name" {
  description = "Name of the single table."
  type        = string
}

variable "package_path" {
  description = "Local path to the arm64 zip artifact containing the bootstrap binary."
  type        = string
}

variable "parameter_names" {
  description = "Names of the SSM SecureString parameters created outside Terraform. Only names are referenced."
  type        = list(string)
}

variable "telegram_token_param" {
  description = "Name of the parameter holding the Telegram token. Only the name is passed to the function."
  type        = string

  validation {
    condition     = !strcontains(var.telegram_token_param, "/") || startswith(var.telegram_token_param, "/")
    error_message = "telegram_token_param with a path must start with a forward slash, as Parameter Store requires."
  }
}

variable "config" {
  description = "Non-secret runtime settings encoded as JOBRADAR_CONFIG_JSON. Production requires governor.require_snapshot true so the function never runs without provider usage data, unless free_plan is true."
  type        = any
  default     = {}

  validation {
    condition     = var.free_plan || try(jsondecode(jsonencode(var.config)).governor.require_snapshot == true, false)
    error_message = "config must encode JSON whose governor.require_snapshot is true, unless free_plan is true."
  }
}

variable "free_plan" {
  description = "True only while the AWS account is on the Free plan, which is not charged. It lets config leave governor.require_snapshot false, so the governor runs on its own ledger."
  type        = bool
  default     = false
}

variable "reserve_concurrency" {
  description = "Reserve one concurrent execution only after checking unreserved concurrency minus 100 is at least 1."
  type        = bool
  default     = false
}

variable "schedule_enabled" {
  description = "Approved enabled state of the schedule. Disabled by default until review and emergency-state recheck."
  type        = bool
  default     = false
}

variable "prevent_destroy_table" {
  description = "Protect the table from destroy. Production sets true, development false."
  type        = bool
  default     = false
}

variable "budget_email" {
  description = "Protected budget notification recipient. Sensitive, no default, never committed."
  type        = string
  sensitive   = true
}

variable "usage_limit" {
  description = "Reviewed allowance for the monitored usage dimension. The usage budget threshold is usage_limit multiplied by cutoff."
  type        = number
}

variable "usage_unit" {
  description = "Reviewed unit of the monitored usage dimension. Confirm against the account before apply."
  type        = string
}

variable "usage_budget_enabled" {
  description = "Create the usage budget only when true. Its usage-type filter is not verified against a real account."
  type        = bool
  default     = false
}

variable "cutoff" {
  description = "Safety cutoff fraction applied to the usage allowance."
  type        = number
  default     = 0.9
}

variable "create_oidc_provider" {
  description = "Create the GitHub OIDC provider when true, otherwise reference existing_oidc_provider_arn."
  type        = bool
  default     = true
}

variable "existing_oidc_provider_arn" {
  description = "ARN of an existing GitHub OIDC provider, used when create_oidc_provider is false."
  type        = string
  default     = ""
}
