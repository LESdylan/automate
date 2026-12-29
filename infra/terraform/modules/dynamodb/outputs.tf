output "table_name" {
  description = "Name of the single table."
  value       = try(aws_dynamodb_table.protected[0].name, aws_dynamodb_table.unprotected[0].name)
}

output "table_arn" {
  description = "ARN of the single table."
  value       = try(aws_dynamodb_table.protected[0].arn, aws_dynamodb_table.unprotected[0].arn)
}
