variable "region" {
  type    = string
  default = "eu-central-1"
}

variable "ops_bucket" {
  type = string
}

variable "instance_type" {
  type    = string
  default = "c8g.16xlarge" # 64 vCPU compute-optimised Graviton: cheapest core of any family
  # over the week measured (~$0.0129/vCPU-hr Spot vs ~$0.0256 for the
  # memory-optimised family). No second EBS volume is attached: parts
  # spill briefly to the root volume and are deleted right after upload
  # (see the root_block_device comment in main.tf), never accumulating
  # into a large scratch-disk workload.
}

variable "market" {
  type    = string
  default = "spot"
  validation {
    condition     = contains(["spot", "ondemand"], var.market)
    error_message = "market must be spot or ondemand"
  }
}

variable "years" {
  type    = string
  default = "2022,2023,2024,2025,2026"
  validation {
    # The root volume (root_block_device in main.tf) is sized for at most 5
    # years running concurrently, each with up to 12 open monthly parts. That
    # arithmetic is an assumption, not a law of nature, and a free-text list
    # exceeding it would otherwise starve the disk silently hours into an
    # unattended run rather than failing here at launch.
    #
    # Count entries that actually carry a year, not raw comma-separated
    # fields: split(",", "2022,2023,2024,2025,2026,") on a trailing-comma
    # typo produces 6 fields, the last one empty, and length() alone would
    # refuse a genuinely 5-year list while blaming a count that isn't the
    # count of years. Trim and drop empties first so only real years are
    # counted; a run of consecutive commas or surrounding whitespace never
    # inflates the count.
    #
    # The same trim-and-drop is applied in main.tf (local.years) to the list
    # that actually reaches the instance, so what this validation counts and
    # what buildgreeks parses are the same set of fields. Without that, a
    # trailing comma passes here and then fails on the instance, hours of
    # launch away from the operator, as `bad year ""` — a refusal that is free
    # at plan time turned into a billed instance and a destroy.
    condition     = length([for y in split(",", var.years) : y if trimspace(y) != ""]) >= 1 && length([for y in split(",", var.years) : y if trimspace(y) != ""]) <= 5
    error_message = "years must list between 1 and 5 comma-separated years: the root volume in terraform/run/main.tf is sized for at most 5 years running concurrently, and an empty list gives the instance nothing to do. Shrink the list, or resize the volume first and raise this limit to match."
  }
}

variable "watchdog_hours" {
  type    = number
  default = 12
}

variable "job_prefix" {
  type    = string
  default = "daily_greeks_v2/_jobs"
}
