variable "region" {
  type    = string
  default = "eu-central-1"
}

variable "data_bucket" {
  description = "S3 bucket storing daily_greeks/ inputs and daily_greeks_v2/ outputs"
  type        = string
}

variable "iam_role_path" {
  description = "Optional IAM path prefix for the EC2 instance role and instance profile"
  type        = string
  default     = "/"
}

variable "permissions_boundary_arn" {
  description = "Optional IAM permissions boundary ARN attached to the EC2 instance role"
  type        = string
  default     = null
}
