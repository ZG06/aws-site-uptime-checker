output "ec2_instance_id" {
  description = "EC2 instance ID"
  value = aws_instance.ec2_instance.id
}

output "s3_bucket_name" {
  value = aws_s3_bucket.url_storage_bucket.id
}