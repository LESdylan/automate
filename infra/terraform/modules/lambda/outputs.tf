output "function_name" {
  description = "Name of the discovery function."
  value       = aws_lambda_function.this.function_name
}

output "function_arn" {
  description = "Predetermined ARN of the discovery function."
  value       = var.function_arn
}
