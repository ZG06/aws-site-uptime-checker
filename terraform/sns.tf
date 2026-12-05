# Daily report SNS topic
resource "aws_sns_topic" "daily_report" {
  name = "${var.project_name}-sns-daily-report-topic"
}

# Email subscription for the daily report topic
resource "aws_sns_topic_subscription" "email_daily_report" {
  topic_arn = aws_sns_topic.daily_report.arn
  protocol  = "email"
  endpoint  = var.daily_report_email
}

# Website status SNS topic
resource "aws_sns_topic" "website_status" {
  name = "${var.project_name}-sns-website-status-topic"
}

# Email subscription for the website status alerts
resource "aws_sns_topic_subscription" "email_website_status" {
  topic_arn = aws_sns_topic.website_status.arn
  protocol  = "email"
  endpoint  = var.daily_report_email
}

# SMS subscription for the website status alerts
resource "aws_sns_topic_subscription" "sms_website_status" {
  topic_arn = aws_sns_topic.website_status.arn
  protocol  = "sms"
  endpoint  = var.website_status_phone
}