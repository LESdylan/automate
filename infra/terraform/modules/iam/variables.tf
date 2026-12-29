variable "partition" {
  description = "AWS partition, for example aws. A variable, never a data source."
  type        = string
  default     = "aws"
}

variable "account_id" {
  description = "AWS account ID. A variable, never a data source."
  type        = string
}

variable "region" {
  description = "Target Region. A variable, never a data source. Used in the scheduler trust SourceArn."
  type        = string
}

variable "schedule_group" {
  description = "Schedule group holding the single schedule. The scheduler trust is limited to this group ARN."
  type        = string
  default     = "default"
}

variable "runtime_role_name" {
  description = "Predetermined name of the Lambda runtime role."
  type        = string
}

variable "scheduler_role_name" {
  description = "Predetermined name of the EventBridge Scheduler invocation role."
  type        = string
}

variable "table_arn" {
  description = "ARN of the single table the runtime role may operate on."
  type        = string
}

variable "log_group_arn" {
  description = "ARN of the dedicated log group, without a trailing wildcard. Log stream permissions append :*."
  type        = string
}

variable "parameter_arns" {
  description = "Exact ARNs of the named SSM SecureString parameters the runtime role may read."
  type        = list(string)
}

variable "function_arn" {
  description = "Predetermined discovery function ARN the scheduler role may invoke."
  type        = string
}

variable "schedule_arn" {
  description = "Predetermined schedule ARN the runtime role may read and update for emergency shutdown."
  type        = string
}
