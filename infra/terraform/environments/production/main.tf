provider "aws" {
  region                      = var.region
  skip_credentials_validation = var.offline
  skip_requesting_account_id  = var.offline
  skip_metadata_api_check     = var.offline
  skip_region_validation      = var.offline
  access_key                  = var.offline ? "mock" : null
  secret_key                  = var.offline ? "mock" : null
}

locals {
  function_name        = "${var.name_prefix}-discovery"
  schedule_name        = "${var.name_prefix}-tick"
  schedule_group       = "default"
  log_group_name       = "/aws/lambda/${local.function_name}"
  runtime_role_name    = "${var.name_prefix}-runtime"
  scheduler_role_name  = "${var.name_prefix}-scheduler"
  deployment_role_name = "${var.name_prefix}-deploy"
  plan_role_name       = "${var.name_prefix}-plan"
  cost_budget_name     = "${var.name_prefix}-cost"
  usage_budget_name    = "${var.name_prefix}-usage"

  table_arn           = "arn:${var.partition}:dynamodb:${var.region}:${var.account_id}:table/${var.table_name}"
  function_arn        = "arn:${var.partition}:lambda:${var.region}:${var.account_id}:function:${local.function_name}"
  schedule_arn        = "arn:${var.partition}:scheduler:${var.region}:${var.account_id}:schedule:${local.schedule_group}/${local.schedule_name}"
  log_group_arn       = "arn:${var.partition}:logs:${var.region}:${var.account_id}:log-group:${local.log_group_name}"
  parameter_arns      = [for n in var.parameter_names : "arn:${var.partition}:ssm:${var.region}:${var.account_id}:parameter/${trimprefix(n, "/")}"]
  runtime_role_arn    = "arn:${var.partition}:iam::${var.account_id}:role/${local.runtime_role_name}"
  scheduler_role_arn  = "arn:${var.partition}:iam::${var.account_id}:role/${local.scheduler_role_name}"
  deployment_role_arn = "arn:${var.partition}:iam::${var.account_id}:role/${local.deployment_role_name}"
  plan_role_arn       = "arn:${var.partition}:iam::${var.account_id}:role/${local.plan_role_name}"

  deployment_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect = "Allow"
        Action = [
          "dynamodb:CreateTable",
          "dynamodb:DescribeTable",
          "dynamodb:UpdateTable",
          "dynamodb:DeleteTable",
          "dynamodb:DescribeTimeToLive",
          "dynamodb:UpdateTimeToLive",
          "dynamodb:DescribeContinuousBackups",
          "dynamodb:UpdateContinuousBackups",
          "dynamodb:ListTagsOfResource",
          "dynamodb:TagResource",
          "dynamodb:UntagResource"
        ]
        Resource = local.table_arn
      },
      {
        Effect = "Allow"
        Action = [
          "lambda:CreateFunction",
          "lambda:GetFunction",
          "lambda:GetFunctionConfiguration",
          "lambda:UpdateFunctionCode",
          "lambda:UpdateFunctionConfiguration",
          "lambda:DeleteFunction",
          "lambda:PutFunctionConcurrency",
          "lambda:DeleteFunctionConcurrency",
          "lambda:GetFunctionEventInvokeConfig",
          "lambda:PutFunctionEventInvokeConfig",
          "lambda:DeleteFunctionEventInvokeConfig",
          "lambda:TagResource",
          "lambda:UntagResource"
        ]
        Resource = local.function_arn
      },
      {
        Effect = "Allow"
        Action = [
          "logs:CreateLogGroup",
          "logs:DescribeLogGroups",
          "logs:PutRetentionPolicy",
          "logs:DeleteLogGroup",
          "logs:TagResource",
          "logs:UntagResource"
        ]
        Resource = local.log_group_arn
      },
      {
        Effect = "Allow"
        Action = [
          "scheduler:CreateSchedule",
          "scheduler:GetSchedule",
          "scheduler:UpdateSchedule",
          "scheduler:DeleteSchedule",
          "scheduler:TagResource",
          "scheduler:UntagResource"
        ]
        Resource = local.schedule_arn
      },
      {
        Effect = "Allow"
        Action = [
          "iam:GetRole",
          "iam:GetRolePolicy",
          "iam:ListRolePolicies",
          "iam:ListAttachedRolePolicies"
        ]
        Resource = [local.runtime_role_arn, local.scheduler_role_arn]
      },
      {
        Effect   = "Allow"
        Action   = "iam:PassRole"
        Resource = [local.runtime_role_arn, local.scheduler_role_arn]
        Condition = {
          StringEquals = {
            "iam:PassedToService" = ["lambda.amazonaws.com", "scheduler.amazonaws.com"]
          }
        }
      }
    ]
  })

  plan_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect = "Allow"
        Action = [
          "dynamodb:DescribeTable",
          "dynamodb:DescribeTimeToLive",
          "dynamodb:DescribeContinuousBackups",
          "dynamodb:ListTagsOfResource"
        ]
        Resource = local.table_arn
      },
      {
        Effect = "Allow"
        Action = [
          "lambda:GetFunction",
          "lambda:GetFunctionConfiguration",
          "lambda:GetFunctionEventInvokeConfig",
          "lambda:GetFunctionConcurrency",
          "lambda:ListTags"
        ]
        Resource = local.function_arn
      },
      {
        Effect   = "Allow"
        Action   = ["logs:DescribeLogGroups"]
        Resource = local.log_group_arn
      },
      {
        Effect   = "Allow"
        Action   = ["scheduler:GetSchedule", "scheduler:ListTagsForResource"]
        Resource = local.schedule_arn
      },
      {
        Effect = "Allow"
        Action = [
          "iam:GetRole",
          "iam:GetRolePolicy",
          "iam:ListRolePolicies",
          "iam:ListAttachedRolePolicies"
        ]
        Resource = [local.runtime_role_arn, local.scheduler_role_arn, local.deployment_role_arn, local.plan_role_arn]
      }
    ]
  })
}

module "dynamodb" {
  source = "../../modules/dynamodb"

  table_name      = var.table_name
  read_capacity   = 10
  write_capacity  = 15
  prevent_destroy = var.prevent_destroy_table
}

module "observability" {
  source = "../../modules/observability"

  function_name     = local.function_name
  retention_in_days = 7
}

module "iam" {
  source = "../../modules/iam"

  partition           = var.partition
  account_id          = var.account_id
  region              = var.region
  schedule_group      = local.schedule_group
  runtime_role_name   = local.runtime_role_name
  scheduler_role_name = local.scheduler_role_name
  table_arn           = local.table_arn
  log_group_arn       = local.log_group_arn
  parameter_arns      = local.parameter_arns
  function_arn        = local.function_arn
  schedule_arn        = local.schedule_arn
}

module "lambda" {
  source = "../../modules/lambda"

  function_name        = local.function_name
  function_arn         = local.function_arn
  package_path         = var.package_path
  runtime_role_arn     = module.iam.runtime_role_arn
  log_group_name       = module.observability.log_group_name
  table_name           = var.table_name
  schedule_name        = local.schedule_name
  telegram_token_param = var.telegram_token_param
  config               = var.config
  reserve_concurrency  = var.reserve_concurrency
}

module "scheduler" {
  source = "../../modules/scheduler"

  schedule_name   = local.schedule_name
  schedule_group  = local.schedule_group
  schedule_arn    = local.schedule_arn
  function_arn    = module.lambda.function_arn
  invoke_role_arn = module.iam.scheduler_role_arn
  enabled         = var.schedule_enabled
}

module "budgets" {
  source = "../../modules/budgets"

  budget_email         = var.budget_email
  cost_budget_name     = local.cost_budget_name
  usage_budget_name    = local.usage_budget_name
  usage_budget_enabled = var.usage_budget_enabled
  usage_limit          = var.usage_limit
  usage_unit           = var.usage_unit
  cutoff               = var.cutoff
}

module "github_oidc" {
  source = "../../modules/github-oidc"

  create_provider       = var.create_oidc_provider
  existing_provider_arn = var.existing_oidc_provider_arn
  partition             = var.partition
  account_id            = var.account_id
  environment           = "production"
  deployment_role_name  = local.deployment_role_name
  plan_role_name        = local.plan_role_name
  deployment_policy     = local.deployment_policy
  plan_policy           = local.plan_policy
}
