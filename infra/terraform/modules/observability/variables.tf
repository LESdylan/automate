variable "function_name" {
  description = "Discovery function name. The dedicated log group is named /aws/lambda/<function_name>."
  type        = string
}

variable "retention_in_days" {
  description = "Log retention in days. The policy check accepts only 1 to 7."
  type        = number
  default     = 7
}
