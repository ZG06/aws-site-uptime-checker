terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.92"
    }
  }

  required_version = ">= 1.2"
}

provider "aws" {
  region = "us-east-1"
}

# GitHub OIDC Identity Provider
resource "aws_iam_openid_connect_provider" "oidc_provider" {
  url            = "https://token.actions.githubusercontent.com"
  client_id_list = ["sts.amazonaws.com"]
}

# Configure trust policy
data "aws_iam_policy_document" "oidc" {
  statement {
    actions = ["sts:AssumeRoleWithWebIdentity"]

    principals {
      type        = "Federated"
      identifiers = [aws_iam_openid_connect_provider.oidc_provider.arn]
    }

    condition {
      test     = "StringEquals"
      values   = ["sts.amazonaws.com"]
      variable = "token.actions.githubusercontent.com:aud"
    }

    condition {
      test = "StringEquals"
      values = [
        "repo:ZG06@92268833/aws-site-uptime-checker@1433109029:ref:refs/heads/main"
      ]
      variable = "token.actions.githubusercontent.com:sub"
    }
  }
}


# Create IAM role for GitHub Actions
resource "aws_iam_role" "github_actions" {
  name               = "uptime-checker-github-action-role"
  assume_role_policy = data.aws_iam_policy_document.oidc.json
}

# Least-Privilege permissions policy
data "aws_iam_policy_document" "github_permissions" {
  statement {
    effect = "Allow"
    actions = [
      "ecr:GetAuthorizationToken",
      "ssm:GetCommandInvocation",
      "sts:GetCallerIdentity"
    ]
    resources = ["*"]
  }

  statement {
    effect = "Allow"
    actions = [
      "ecr:BatchCheckLayerAvailability",
      "ecr:BatchGetImage",
      "ecr:CompleteLayerUpload",
      "ecr:InitiateLayerUpload",
      "ecr:PutImage",
      "ecr:UploadLayerPart",
      "ecr:GetDownloadUrlForLayer"
    ]
    resources = ["arn:aws:ecr:us-east-1:049584025934:repository/uptime-checker"]
  }

  statement {
    effect    = "Allow"
    actions   = ["ssm:SendCommand"]
    resources = ["arn:aws:ssm:us-east-1::document/AWS-RunShellScript"]
  }

  statement {
    effect    = "Allow"
    actions   = ["ssm:SendCommand"]
    resources = ["arn:aws:ec2:us-east-1:049584025934:instance/*"]

    condition {
      test     = "StringEquals"
      variable = "aws:ResourceTag/Project"
      values   = ["uptime-checker"]
    }
  }
}

# Convert the document into a JSON policy
resource "aws_iam_policy" "github_actions_policy" {
  name        = "uptime-checker-github-actions-policy"
  description = "Least privilege execution policy for uptime-checker"
  policy      = data.aws_iam_policy_document.github_permissions.json
}

# Attach the policy to the role
resource "aws_iam_role_policy_attachment" "github_actions_attach" {
  role       = aws_iam_role.github_actions.name
  policy_arn = aws_iam_policy.github_actions_policy.arn
}

# ------------

# S3 storage bucket for Terraform state
resource "aws_s3_bucket" "state_storage_bucket" {
  bucket = "uptime-checker-state-storage-bucket"

  lifecycle {
    prevent_destroy = true
  }
}

# Block all public access to the bucket
resource "aws_s3_bucket_public_access_block" "state_bucket_public_access_rules" {
  bucket = aws_s3_bucket.state_storage_bucket.id

  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_versioning" "state_bucket_versioning" {
  bucket = aws_s3_bucket.state_storage_bucket.id
  versioning_configuration {
    status = "Enabled"
  }
}

# Apply bucket encryption
resource "aws_s3_bucket_server_side_encryption_configuration" "bucket_encryptions" {
  bucket = aws_s3_bucket.state_storage_bucket.id
  
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}