resource "aws_cloudwatch_log_group" "bridge" {
  name              = "/aws/lambda/${local.name}-judge-bridge"
  retention_in_days = 14
}
resource "aws_iam_role" "bridge" {
  name = "${local.name}-judge-bridge"
  assume_role_policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Principal = { Service = "lambda.amazonaws.com" }, Action = "sts:AssumeRole" }]
  })
}
resource "aws_iam_role_policy" "bridge" {
  role = aws_iam_role.bridge.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      { Effect = "Allow", Action = ["logs:CreateLogStream", "logs:PutLogEvents"], Resource = "${aws_cloudwatch_log_group.bridge.arn}:*" },
      { Effect = "Allow", Action = ["secretsmanager:GetSecretValue"], Resource = var.database.secret_arn },
      { Effect = "Allow", Action = ["lambda:InvokeFunction"], Resource = aws_lambda_function.notify.arn },
      { Effect = "Allow", Action = ["s3:PutObject"], Resource = "${aws_s3_bucket.jobs.arn}/jobs/*" },
      { Effect = "Allow", Action = ["sqs:SendMessage"], Resource = [aws_sqs_queue.queue["requests"].arn, aws_sqs_queue.queue["requests-b"].arn] },
      { Effect = "Allow", Action = ["sqs:ReceiveMessage", "sqs:DeleteMessage", "sqs:GetQueueAttributes"], Resource = aws_sqs_queue.queue["results"].arn },
      { Effect = "Allow", Action = ["ec2:CreateNetworkInterface", "ec2:DescribeNetworkInterfaces", "ec2:DescribeSubnets", "ec2:DeleteNetworkInterface", "ec2:AssignPrivateIpAddresses", "ec2:UnassignPrivateIpAddresses"], Resource = "*" },
      # Capacity: start pool hosts and set hold deadlines and release marks; never stop, terminate or rename them.
      { Effect = "Allow", Action = ["ec2:DescribeInstances"], Resource = "*" },
      { Effect = "Allow", Action = ["ec2:StartInstances"], Resource = "arn:aws:ec2:${var.aws_region}:*:instance/*", Condition = { StringEquals = { "aws:ResourceTag/JudgePool" = local.name } } },
      {
        Effect    = "Allow", Action = ["ec2:CreateTags"], Resource = "arn:aws:ec2:${var.aws_region}:*:instance/*",
        Condition = { StringEquals = { "aws:ResourceTag/JudgePool" = local.name }, "ForAllValues:StringEquals" = { "aws:TagKeys" = ["JudgeHoldUntil", "JudgePlanHoldUntil", "JudgeRelease"] } }
      }
    ]
  })
}
locals {
  request_queue_urls = { a = aws_sqs_queue.queue["requests"].url, b = aws_sqs_queue.queue["requests-b"].url }
}
# Reads the live bridge so a stale request_lane cannot silently switch lanes.
# The data source fails the plan when the function does not exist, so it is gated by
# check_live_request_lane (set false only for a first-time build); count = 0 skips the check.
data "aws_lambda_function" "bridge_live" {
  count         = var.check_live_request_lane ? 1 : 0
  function_name = "${local.name}-judge-bridge"
}
resource "aws_lambda_function" "bridge" {
  function_name                  = "${local.name}-judge-bridge"
  role                           = aws_iam_role.bridge.arn
  handler                        = "bootstrap"
  runtime                        = "provided.al2023"
  architectures                  = ["arm64"]
  timeout                        = 120
  memory_size                    = 256
  s3_bucket                      = aws_s3_object.bridge.bucket
  s3_key                         = aws_s3_object.bridge.key
  s3_object_version              = aws_s3_object.bridge.version_id
  source_code_hash               = filebase64sha256(var.bridge_package_path)
  reserved_concurrent_executions = 5
  vpc_config {
    subnet_ids                  = var.database.subnet_ids
    security_group_ids          = [var.database.security_group_id]
    ipv6_allowed_for_dual_stack = true
  }
  environment {
    variables = {
      DATABASE_HOST                 = var.database.host
      DATABASE_NAME                 = var.database.name
      DATABASE_SECRET_ARN           = var.database.secret_arn
      AWS_USE_DUALSTACK_ENDPOINT    = "true"
      JUDGE_JOB_BUCKET              = aws_s3_bucket.jobs.id
      JUDGE_REQUEST_QUEUE_URL       = local.request_queue_urls[var.request_lane]
      JUDGE_RUNTIME_DIGEST          = var.runtime_digest
      JUDGE_PREVIOUS_RUNTIME_DIGEST = var.previous_runtime_digest
      JUDGE_ENABLED_RUNTIMES        = join(",", var.enabled_runtimes)
      JUDGE_CAPACITY_ENABLED        = tostring(var.capacity_enabled)
      JUDGE_POOL                    = local.name
      JUDGE_BURST_MIN_PARTICIPANTS  = tostring(var.burst_min_participants)
      JUDGE_CONTEST_DEFAULT_HOSTS   = tostring(var.contest_default_hosts)

      PUBLICATION_ALERT_FUNCTION        = aws_lambda_function.notify.function_name
      PUBLICATION_ALERT_ACCOUNT_COUNT   = tostring(var.publication_alert_account_count)
      PUBLICATION_ALERT_ACCOUNT_MINUTES = tostring(var.publication_alert_account_minutes)
      PUBLICATION_ALERT_SITE_COUNT      = tostring(var.publication_alert_site_count)
      PUBLICATION_ALERT_SITE_MINUTES    = tostring(var.publication_alert_site_minutes)
      PUBLIC_SITE_URL                   = var.public_site_url
    }
  }
  lifecycle {
    precondition {
      condition     = var.contest_default_hosts <= var.burst_worker_count + 1
      error_message = "contest_default_hosts cannot exceed the pool (burst_worker_count + 1 primary)."
    }
    precondition {
      condition     = !var.enabled || var.runtime_digest != ""
      error_message = "Install and smoke-test the runtime before enabling dispatch."
    }
    precondition {
      condition     = !var.capacity_enabled || var.runtime_digest != ""
      error_message = "Tag the pool with a smoke-tested runtime before the bridge starts hosts."
    }
    precondition {
      condition     = length(data.aws_lambda_function.bridge_live) == 0 || try(data.aws_lambda_function.bridge_live[0].environment[0].variables.JUDGE_REQUEST_QUEUE_URL, local.request_queue_urls[var.request_lane]) == local.request_queue_urls[var.request_lane]
      error_message = "request_lane differs from the live bridge. Only judge/rollout.py switches lanes; set request_lane to the live lane."
    }
  }
  depends_on = [aws_iam_role_policy.bridge]
}
resource "aws_cloudwatch_event_rule" "dispatch" {
  name                = "${local.name}-judge-dispatch"
  schedule_expression = "rate(1 minute)"
  state               = var.enabled ? "ENABLED" : "DISABLED"
}
resource "aws_cloudwatch_event_target" "dispatch" {
  rule = aws_cloudwatch_event_rule.dispatch.name
  arn  = aws_lambda_function.bridge.arn
}
resource "aws_lambda_permission" "dispatch" {
  statement_id  = "EventBridgeDispatch"
  action        = "lambda:InvokeFunction"
  function_name = aws_lambda_function.bridge.function_name
  principal     = "events.amazonaws.com"
  source_arn    = aws_cloudwatch_event_rule.dispatch.arn
}
resource "aws_lambda_event_source_mapping" "results" {
  event_source_arn        = aws_sqs_queue.queue["results"].arn
  function_name           = aws_lambda_function.bridge.arn
  batch_size              = 1
  function_response_types = ["ReportBatchItemFailures"]
  enabled                 = var.enabled
}
resource "aws_cloudwatch_metric_alarm" "dead" {
  for_each            = aws_sqs_queue.dead
  alarm_name          = "${local.name}-judge-${each.key}-dead"
  comparison_operator = "GreaterThanThreshold"
  evaluation_periods  = 1
  metric_name         = "ApproximateNumberOfMessagesVisible"
  namespace           = "AWS/SQS"
  period              = 60
  statistic           = "Maximum"
  threshold           = 0
  treat_missing_data  = "notBreaching"
  dimensions          = { QueueName = each.value.name }
  actions_enabled     = var.alerts_enabled
  alarm_actions       = local.alarm_actions
  ok_actions          = local.alarm_actions
}
