# Ephemeral instance that runs the job and self-terminates when done, on Spot
# by default (var.market, overridable to "ondemand"). The launch workflow
# applies this and exits without waiting; a separate, manually-fired destroy
# workflow reconciles state and removes whatever the instance didn't already
# tear down itself. That launch/destroy split is unrelated to the purchase
# model and stays the same either way: a Spot reclamation and a watchdog
# firing both leave the instance gone but the run stack still to be torn
# down, exactly like a clean exit does.
#
# Losing the instance to a Spot reclamation is no longer the loss of
# everything computed so far (design spec section 5, revised 2026-09-12):
# parts upload and are deleted locally as they close, a checkpoint is taken
# every --checkpoint-rows input rows, and a watcher on this instance polls
# the metadata service for the two-minute interruption notice and forces one
# more checkpoint before exiting. `buildgreeks` exits 2 (not 1) when it was
# cut short this way; the user-data below treats that as a normal outcome,
# not a failure. Firing the launch workflow again picks the same years up
# from their checkpoints rather than recomputing them.
terraform {
  required_version = ">= 1.10"
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 6.0" }
  }
  backend "s3" {}
}

provider "aws" {
  region = var.region
  default_tags {
    tags = { ManagedBy = "terraform", Repo = "consolidate_and_build_greeks", project = "buildgreeks" }
  }
}

data "terraform_remote_state" "core" {
  backend = "s3"
  config = {
    bucket = var.ops_bucket
    key    = "tfstate/buildgreeks/core.tfstate"
    region = var.region
  }
}

data "aws_ssm_parameter" "al2023_arm64" {
  name = "/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-arm64"
}

locals {
  core = data.terraform_remote_state.core.outputs
  # Normalise the free-text year list once, here, where it is turned into the
  # instance's command line: trim each field and drop the empty ones. This is
  # the same arithmetic var.years' validation counts with, so the list the
  # validation accepts and the list buildgreeks parses are the same one. A
  # trailing comma or a stray space would otherwise reach --years intact and
  # fail on the instance with `bad year ""` — turning a refusal that is free
  # and instant at plan time into a launched, billed instance that must then
  # be destroyed.
  years = join(",", [for y in split(",", var.years) : trimspace(y) if trimspace(y) != ""])
  user_data = join("\n", [
    "#!/bin/bash",
    "export DATA_BUCKET='${local.core.data_bucket}'",
    "export AWS_REGION='${var.region}'",
    "export JOB='s3://${local.core.data_bucket}/${var.job_prefix}'",
    "export YEARS='${local.years}'",
    "export BIN='s3://${local.core.data_bucket}/${var.job_prefix}/code/buildgreeks'",
    "export WATCHDOG_HOURS='${var.watchdog_hours}'",
    file("${path.module}/userdata.sh"),
  ])
}

resource "aws_instance" "job" {
  ami                    = data.aws_ssm_parameter.al2023_arm64.value
  instance_type          = var.instance_type
  subnet_id              = local.core.subnet_ids[0]
  vpc_security_group_ids = [local.core.security_group_id]
  iam_instance_profile   = local.core.instance_profile_name
  # Spot doesn't support changing this attribute (returns UnsupportedOperation),
  # and it already terminates on
  # shutdown. On-demand has no automatic reclamation, so there it is the only
  # place the instance shuts itself down from (the watchdog and the
  # userdata's own exit path both call `shutdown -h now` either way).
  instance_initiated_shutdown_behavior = var.market == "ondemand" ? "terminate" : null
  user_data                            = local.user_data
  user_data_replace_on_change          = true

  metadata_options {
    http_tokens                 = "required"
    http_put_response_hop_limit = 1
  }

  # No second EBS volume: streaming execution needs no external sort scratch
  # disk. The root volume does hold working state, though, so
  # don't read "no second volume" as "no disk needed" — size it deliberately.
  #
  # Sized for the largest plausible in-flight window, not the whole output
  # (that changed 2026-09-12: parts now upload and are deleted locally as
  # soon as each closes, so the output no longer accumulates on disk — see
  # the header comment above and design spec section 5). What remains on
  # disk at any moment is bounded by how many month-partition parts can be
  # open at once, plus the binary and the log:
  #   - up to 12 monthly writers per year (one open part each) times AT MOST
  #     5 CONCURRENT YEARS = 60 parts in flight. The 5-year ceiling is an
  #     assumption this arithmetic depends on, not a law of nature — it is
  #     var.years' own validation (variables.tf) that makes exceeding it
  #     fail terraform apply rather than starve the disk silently hours into
  #     an unattended run.
  #   - at the 256 MB --target-mb default, that's 60 * 256 MB = 15 GB
  #   - doubled to 30 GB as headroom against a larger --target-mb, or an
  #     open part briefly exceeding the target before a row group triggers
  #     rotation
  #   - plus a few GB for the AL2023 root filesystem, the ~tens-of-MB
  #     buildgreeks binary, and the tee'd job log
  # 40 GB gp3 covers that with room to spare, against the 200 GB the whole
  # five-year output (48 GB in, plus added columns) used to need before
  # incremental upload existed. Resize this together with var.years'
  # validation limit if the 5-year assumption ever needs to change.
  root_block_device {
    volume_size = 40
    volume_type = "gp3"
  }

  dynamic "instance_market_options" {
    for_each = var.market == "spot" ? [1] : []
    content {
      market_type = "spot"
      spot_options {
        spot_instance_type             = "one-time"
        instance_interruption_behavior = "terminate"
      }
    }
  }

  tags = { Name = "buildgreeks-run" }

  lifecycle {
    # The instance self-terminates; a later apply shouldn't try to recreate
    # it because of that.
    ignore_changes = [ami]
  }
}

output "instance_id" { value = aws_instance.job.id }
output "job_prefix" { value = "s3://${local.core.data_bucket}/${var.job_prefix}" }
