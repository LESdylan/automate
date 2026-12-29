output "cost_budget_name" {
  description = "Name of the cost budget."
  value       = aws_budgets_budget.cost.name
}

output "usage_budget_name" {
  description = "Name of the usage budget."
  value       = aws_budgets_budget.usage.name
}
