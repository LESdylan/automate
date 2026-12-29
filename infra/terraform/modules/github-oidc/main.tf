locals {
  issuer_host          = replace(var.issuer, "https://", "")
  created_provider_arn = "arn:${var.partition}:iam::${var.account_id}:oidc-provider/${local.issuer_host}"
  provider_arn         = var.create_provider ? local.created_provider_arn : var.existing_provider_arn
  deployment_role_arn  = "arn:${var.partition}:iam::${var.account_id}:role/${var.deployment_role_name}"
  plan_role_arn        = "arn:${var.partition}:iam::${var.account_id}:role/${var.plan_role_name}"
}

resource "aws_iam_openid_connect_provider" "github" {
  count = var.create_provider ? 1 : 0

  url            = var.issuer
  client_id_list = [var.audience]
}

resource "aws_iam_role" "deployment" {
  name = var.deployment_role_name
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Federated = local.provider_arn }
      Action    = "sts:AssumeRoleWithWebIdentity"
      Condition = {
        StringEquals = {
          "${local.issuer_host}:aud" = var.audience
          "${local.issuer_host}:sub" = "repo:${var.repository}:environment:${var.environment}"
        }
      }
    }]
  })
}

resource "aws_iam_role" "plan" {
  name = var.plan_role_name
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Federated = local.provider_arn }
      Action    = "sts:AssumeRoleWithWebIdentity"
      Condition = {
        StringEquals = {
          "${local.issuer_host}:aud" = var.audience
          "${local.issuer_host}:sub" = [
            "repo:${var.repository}:ref:refs/heads/main",
            "repo:${var.repository}:pull_request"
          ]
        }
      }
    }]
  })
}

resource "aws_iam_role_policy" "deployment" {
  name   = "${var.deployment_role_name}-policy"
  role   = aws_iam_role.deployment.id
  policy = var.deployment_policy
}

resource "aws_iam_role_policy" "plan" {
  name   = "${var.plan_role_name}-policy"
  role   = aws_iam_role.plan.id
  policy = var.plan_policy
}
