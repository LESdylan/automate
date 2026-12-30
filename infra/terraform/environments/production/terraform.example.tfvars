offline               = false
region                = "us-east-1"
account_id            = "000000000000"
partition             = "aws"
name_prefix           = "jobradar-prod"
table_name            = "jobradar"
package_path          = "build/bootstrap.zip"
parameter_names       = ["/jobradar/production/telegram-token"]
telegram_token_param  = "/jobradar/production/telegram-token"
reserve_concurrency   = false
schedule_enabled      = false
prevent_destroy_table = true
budget_email          = "alerts@example.com"
usage_limit           = 400000
usage_unit            = "GB-Seconds"
usage_budget_enabled  = false
cutoff                = 0.9
create_oidc_provider  = true

config = {
  governor = {
    require_snapshot = true
  }
}
