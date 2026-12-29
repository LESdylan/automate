variable "budget_email" {
  description = "Protected notification recipient. Sensitive, no default, never committed. Verify delivery before enablement."
  type        = string
  sensitive   = true
}

variable "cost_budget_name" {
  description = "Name of the USD 1 monthly cost budget."
  type        = string
}

variable "usage_budget_name" {
  description = "Name of the monthly usage budget."
  type        = string
}

variable "usage_budget_enabled" {
  description = "Create the usage budget only when true. The usage-type filter is not verified against a real account, so the default is false."
  type        = bool
  default     = false
}

variable "usage_limit" {
  description = "Reviewed allowance for the monitored usage dimension. The usage threshold is usage_limit multiplied by cutoff."
  type        = number
}

variable "usage_unit" {
  description = "Reviewed unit of the monitored usage dimension. Confirm the unit against the account before apply."
  type        = string
}

variable "cutoff" {
  description = "Safety cutoff fraction applied to the allowance. The default 0.9 matches the 90 percent ordinary-work cutoff."
  type        = number
  default     = 0.9
}
