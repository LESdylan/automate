variable "schedule_name" {
  description = "Predetermined schedule name in the reviewed schedule group."
  type        = string
}

variable "schedule_group" {
  description = "Schedule group holding the single schedule. The scheduler role trust is limited to this group."
  type        = string
  default     = "default"
}

variable "schedule_arn" {
  description = "Predetermined schedule ARN built from the reviewed name, Region, partition and account ID."
  type        = string
}

variable "function_arn" {
  description = "ARN of the discovery function this schedule invokes."
  type        = string
}

variable "invoke_role_arn" {
  description = "ARN of the scheduler role allowed to invoke only this target."
  type        = string
}

variable "enabled" {
  description = "Approved enabled state. Defaults to disabled so a schedule is never enabled before review and emergency-state recheck."
  type        = bool
  default     = false
}
