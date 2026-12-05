output "ec2_instance_id" {
  description = "EC2 instance ID"
  value       = aws_instance.ec2_instance.id
}

output "s3_bucket_name" {
  description = "S3 Bucket Name"
  value       = aws_s3_bucket.url_storage_bucket.id
}

output "db_host" {
  description = "RDS Host Address"
  value       = aws_db_instance.postgres_db.address
}

output "db_port" {
  description = "RDS Port Number"
  value       = aws_db_instance.postgres_db.port
}

output "db_name" {
  description = "RDS Host Name"
  value       = aws_db_instance.postgres_db.db_name
}

output "db_secret_arn" {
  description = "ARN of the RDS-managed Secrets Manager secret"
  value       = aws_db_instance.postgres_db.master_user_secret[0].secret_arn
}

output "sns_daily_report_topic_arn" {
  description = "ARN of the SNS daily report topic"
  value       = aws_sns_topic.daily_report.arn
}

output "sns_website_status_topic_arn" {
  description = "ARN of the SNS website status topic"
  value       = aws_sns_topic.website_status.arn
}