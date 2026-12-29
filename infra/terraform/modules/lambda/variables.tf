variable "function_name" {
  description = "Predetermined discovery function name, derived from the reviewed environment names."
  type        = string
}

variable "function_arn" {
  description = "Predetermined function ARN built from the reviewed name, Region, partition and account ID."
  type        = string
}

variable "package_path" {
  description = "Local path to the arm64 zip artifact containing the bootstrap binary."
  type        = string
}

variable "runtime_role_arn" {
  description = "ARN of the runtime execution role."
  type        = string
}

variable "log_group_name" {
  description = "Dedicated log group name. Creates a dependency on the observability module."
  type        = string
}

variable "table_name" {
  description = "Table name exposed to the function as JOBRADAR_TABLE."
  type        = string
}

variable "schedule_name" {
  description = "Schedule name exposed to the function as JOBRADAR_SCHEDULE_NAME for emergency disablement."
  type        = string
}

variable "telegram_token_param" {
  description = "Name of the SSM SecureString parameter holding the Telegram token. Only the name is passed, never the value."
  type        = string
}

variable "config" {
  description = "Non-secret runtime settings encoded as JOBRADAR_CONFIG_JSON with jsonencode. Nested objects and booleans are preserved."
  type        = any
  default     = {}
}

variable "reserve_concurrency" {
  description = "When true the function reserves one concurrent execution. Set only after checking unreserved concurrency minus 100 is at least 1."
  type        = bool
  default     = false
}
