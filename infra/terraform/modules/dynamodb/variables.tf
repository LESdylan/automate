variable "table_name" {
  description = "Name of the single regional table."
  type        = string
}

variable "hash_key" {
  description = "Partition key attribute name."
  type        = string
  default     = "pk"
}

variable "range_key" {
  description = "Sort key attribute name."
  type        = string
  default     = "sk"
}

variable "expiry_attribute" {
  description = "Attribute holding the epoch seconds used by TTL expiry."
  type        = string
  default     = "expires_at"
}

variable "read_capacity" {
  description = "Fixed provisioned read capacity units. The policy check rejects values above 10."
  type        = number
  default     = 10
}

variable "write_capacity" {
  description = "Fixed provisioned write capacity units. The policy check rejects values above 15."
  type        = number
  default     = 15
}

variable "prevent_destroy" {
  description = "When true the table carries prevent_destroy. Production sets true, development false."
  type        = bool
  default     = false
}
