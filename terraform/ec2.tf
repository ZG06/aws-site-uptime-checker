data "aws_ami" "amazon_linux" {
  most_recent = true
  owners      = ["amazon"]

  filter {
    name   = "name"
    values = ["al2023-ami-2023.*-x86_64"]
  }
}

resource "aws_instance" "ec2_instance" {
  ami                         = data.aws_ami.amazon_linux.id
  instance_type               = "t3.micro"
  subnet_id                   = aws_subnet.public_subnet.id
  vpc_security_group_ids      = [aws_security_group.sg_ec2.id]
  user_data_replace_on_change = false
  iam_instance_profile        = aws_iam_instance_profile.ec2_profile.name
  depends_on = [
    aws_iam_role_policy_attachment.ec2_attach,  # Attach policy before trying to pull the image from ECR
    aws_db_instance.postgres_db,                # Create the DB before fetching the password from Secrets Manager
    aws_cloudwatch_log_group.docker_log_group   # Create a CloudWatch log group before launching the instance
  ]

  user_data = <<-EOF
#!/bin/bash
set -euxo pipefail
dnf install -y docker
mkdir -p /etc/docker
cat <<JSON > /etc/docker/daemon.json
{
  "log-driver": "awslogs",
  "log-opts": {
    "awslogs-region": "${var.aws_region}",
    "awslogs-group": "/ec2/${var.project_name}",
    "awslogs-stream": "uptime-checker",
    "awslogs-create-group": "false",
    "mode": "non-blocking",
    "max-buffer-size": "4m"
  }
}
JSON
systemctl enable --now docker

usermod -aG docker ec2-user

aws ecr get-login-password --region ${var.aws_region} | docker login --username AWS --password-stdin ${aws_ecr_repository.ecr_repo.repository_url}

docker pull ${aws_ecr_repository.ecr_repo.repository_url}:latest
docker run -d \
  --name uptime-checker \
  --restart unless-stopped \
  -e AWS_REGION=${var.aws_region} \
  -e S3_BUCKET="${aws_s3_bucket.url_storage_bucket.bucket}" \
  -e DB_HOST="${aws_db_instance.postgres_db.address}" \
  -e DB_PORT="5432" \
  -e DB_NAME="${aws_db_instance.postgres_db.db_name}" \
  -e DB_SECRET_ARN="${aws_db_instance.postgres_db.master_user_secret[0].secret_arn}" \
  -e SNS_DAILY_REPORT_TOPIC_ARN="${aws_sns_topic.daily_report.arn}" \
  -e SNS_WEBSITE_STATUS_TOPIC_ARN="${aws_sns_topic.website_status.arn}" \
  ${aws_ecr_repository.ecr_repo.repository_url}:latest \
  -key urls.json

    cat <<VARS > /usr/local/bin/watch-uptime-checker.sh
#!/usr/bin/env bash
set -euo pipefail
export PATH=/usr/local/bin:/usr/bin:/bin

CONTAINER_NAME="uptime-checker"
SNS_TOPIC_ARN="${aws_sns_topic.website_status.arn}"
AWS_REGION="${var.aws_region}"
STATE_FILE="/var/run/uptime-checker-alerted"
VARS

    cat <<'CHECK' >> /usr/local/bin/watch-uptime-checker.sh
STATUS=$(docker inspect -f '{{.State.Status}}' "$CONTAINER_NAME" 2>/dev/null || echo "missing")

if [ "$STATUS" != "running" ]; then
  if [ ! -f "$STATE_FILE" ]; then
    aws sns publish \
      --topic-arn "$SNS_TOPIC_ARN" \
      --subject "ALERT: $CONTAINER_NAME container is $STATUS" \
      --message "Container '$CONTAINER_NAME' on $(hostname) is in state '$STATUS' at $(date -u '+%Y-%m-%d %H:%M:%S UTC')." \
      --region "$AWS_REGION"
    touch "$STATE_FILE"
  fi
else
  if [ -f "$STATE_FILE" ]; then
    aws sns publish \
      --topic-arn "$SNS_TOPIC_ARN" \
      --subject "RECOVERED: $CONTAINER_NAME container is running" \
      --message "Container '$CONTAINER_NAME' on $(hostname) recovered and is running at $(date -u '+%Y-%m-%d %H:%M:%S UTC')." \
      --region "$AWS_REGION"
    rm -f "$STATE_FILE"
  fi
fi
CHECK

    chmod +x /usr/local/bin/watch-uptime-checker.sh

    cat <<'UNIT' > /etc/systemd/system/watch-uptime-checker.service
[Unit]
Description=Watchdog for uptime-checker Docker container
After=docker.service
Requires=docker.service

[Service]
Type=oneshot
ExecStart=/usr/local/bin/watch-uptime-checker.sh
UNIT

    cat <<'TIMER' > /etc/systemd/system/watch-uptime-checker.timer
[Unit]
Description=Run uptime-checker container watchdog every minute

[Timer]
OnBootSec=1min
OnUnitActiveSec=1min
AccuracySec=1s

[Install]
WantedBy=timers.target
TIMER

systemctl daemon-reload
systemctl enable --now watch-uptime-checker.timer
  EOF

  tags = {
    Name = "${var.project_name}-ec2"
  }
}