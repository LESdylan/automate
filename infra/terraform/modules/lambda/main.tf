resource "aws_lambda_function" "this" {
  function_name                  = var.function_name
  role                           = var.runtime_role_arn
  runtime                        = "provided.al2023"
  handler                        = "bootstrap"
  package_type                   = "Zip"
  filename                       = var.package_path
  source_code_hash               = filebase64sha256(var.package_path)
  architectures                  = ["arm64"]
  memory_size                    = 256
  timeout                        = 15
  reserved_concurrent_executions = var.reserve_concurrency ? 1 : -1

  ephemeral_storage {
    size = 512
  }

  environment {
    variables = {
      JOBRADAR_CONFIG_JSON          = jsonencode(var.config)
      JOBRADAR_TABLE                = var.table_name
      JOBRADAR_SCHEDULE_NAME        = var.schedule_name
      JOBRADAR_TELEGRAM_TOKEN_PARAM = var.telegram_token_param
    }
  }

  logging_config {
    log_group  = var.log_group_name
    log_format = "JSON"
  }
}

resource "aws_lambda_function_event_invoke_config" "this" {
  function_name                = aws_lambda_function.this.function_name
  maximum_retry_attempts       = 0
  maximum_event_age_in_seconds = 60
}
