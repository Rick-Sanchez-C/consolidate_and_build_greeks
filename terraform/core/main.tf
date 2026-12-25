# Persistent resources for the greeks rebuild job: an EC2 instance role
# (supporting an optional IAM path and permissions boundary), its instance
# profile, and an egress-only security group.
terraform {
  required_version = ">= 1.10"
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 6.0" }
  }
  backend "s3" {}
}

# No default_tags: when a permissions boundary is enforced, the deploy role
# may only iam:TagRole under the boundary's condition, and the provider tags
# the role in a separate call that does not carry it.
provider "aws" {
  region = var.region
}

data "aws_s3_bucket" "data" { bucket = var.data_bucket }

resource "aws_iam_role" "instance" {
  name                 = "buildgreeks-instance"
  path                 = var.iam_role_path
  permissions_boundary = var.permissions_boundary_arn
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "ec2.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

# Read-only access to the source dataset (daily_greeks/*_final.parquet is
# never modified by this job); read/write under daily_greeks_v2/ for the
# rebuilt output, the uploaded binary, the job's logs, and — added
# 2026-09-12 once Task 2 of the resumable-and-spot plan surfaced the gap —
# the checkpoint the instance reads back at startup.
#
# Added 2026-09-12: a resumed run reads
# daily_greeks_v2/_checkpoint/{year}.json before doing anything else (design
# spec section 5, revised the same day), and that read was denied under the
# policy below, which only granted s3:GetObject on daily_greeks/* and
# daily_greeks_v2/_jobs/code/*. Every resumed run would have failed with
# access denied, and only on the instance — nothing in the test suite
# exercises this IAM policy, so nothing would have caught it. s3:GetObject is
# folded into the existing daily_greeks_v2/* statement below rather than
# added as a new one, because that is the prefix the role already holds
# s3:PutObject on: the grant adds no reach beyond what the role already owns.
resource "aws_iam_role_policy" "instance" {
  name = "s3-greeks-access"
  role = aws_iam_role.instance.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect   = "Allow"
        Action   = ["s3:ListBucket", "s3:GetBucketLocation"]
        Resource = [data.aws_s3_bucket.data.arn]
      },
      {
        Effect   = "Allow"
        Action   = ["s3:GetObject"]
        Resource = ["${data.aws_s3_bucket.data.arn}/daily_greeks/*"]
      },
      {
        Effect   = "Allow"
        Action   = ["s3:GetObject"]
        Resource = ["${data.aws_s3_bucket.data.arn}/daily_greeks_v2/_jobs/code/*"]
      },
      {
        Effect   = "Allow"
        Action   = ["s3:GetObject", "s3:PutObject", "s3:AbortMultipartUpload", "s3:DeleteObject"]
        Resource = ["${data.aws_s3_bucket.data.arn}/daily_greeks_v2/*"]
      },
    ]
  })
}

resource "aws_iam_instance_profile" "instance" {
  name = "buildgreeks-instance"
  path = var.iam_role_path
  role = aws_iam_role.instance.name
}

data "aws_vpc" "default" { default = true }

data "aws_subnets" "default" {
  filter {
    name   = "vpc-id"
    values = [data.aws_vpc.default.id]
  }
}

resource "aws_security_group" "run" {
  name        = "buildgreeks-run"
  description = "buildgreeks run egress only"
  vpc_id      = data.aws_vpc.default.id
  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }
  tags = { ManagedBy = "terraform", Repo = "consolidate_and_build_greeks", project = "buildgreeks" }
}
