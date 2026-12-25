output "instance_profile_name" { value = aws_iam_instance_profile.instance.name }
output "security_group_id" { value = aws_security_group.run.id }
output "subnet_ids" { value = data.aws_subnets.default.ids }
output "data_bucket" { value = data.aws_s3_bucket.data.bucket }
