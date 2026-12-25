# Body of the user-data. Terraform prepends the shebang and the variables
# DATA_BUCKET, AWS_REGION, JOB, YEARS, BIN and WATCHDOG_HOURS.
exec > >(tee /var/log/job.log) 2>&1
export HOME=/root   # user-data runs without HOME, which the AWS CLI needs
                    # for a stable config/credentials lookup location.
set -x
finish() {
  RC=$?
  kill $TAILER 2>/dev/null
  echo "EXIT_CODE=$RC"
  aws s3 cp /var/log/job.log "$JOB/logs/job-$(date +%Y%m%dT%H%M%S)-rc$RC.log"
  echo done > /tmp/done && aws s3 cp /tmp/done "$JOB/logs/done"
  shutdown -h now
}
trap finish EXIT
( sleep $((WATCHDOG_HOURS*3600)); echo "WATCHDOG: limit reached"; shutdown -h now ) &
( while true; do aws s3 cp /var/log/job.log "$JOB/logs/current.log" --quiet || true; sleep 120; done ) & TAILER=$!

mkdir -p /opt/job && aws s3 cp "$BIN" /opt/job/buildgreeks && chmod +x /opt/job/buildgreeks
mkdir -p /data/out
# --aws-profile "" uses the default AWS credential chain, which resolves to
# this instance's IAM role via EC2 instance metadata (IMDSv2).
/opt/job/buildgreeks --bucket "$DATA_BUCKET" --region "$AWS_REGION" --years "$YEARS" --out /data/out --mode headless --aws-profile ""
BUILD_RC=$?
# buildgreeks publishes its own output as it goes (design spec section 5,
# revised 2026-09-12): each part uploads and is deleted locally as soon as
# its writer closes it, a checkpoint is written every --checkpoint-rows
# input rows, and a year's manifest — the publication gate a reader waits
# on — is written only once that year finishes. There is nothing left for
# this script to upload; the `finish` trap above already ships the log and
# marks completion unconditionally, on every exit code.
#
# Exit code 2 means the run was cut short cleanly by a Spot interruption
# notice or a cancelled run, with a final checkpoint already written for
# every year in flight (cmd/buildgreeks/main.go's exit-code contract) — a
# normal outcome, not a failure, and the checkpoint is left exactly where it
# is for the next run to find. Firing the launch workflow again resumes
# every year from its checkpoint rather than recomputing it. Only a nonzero
# code other than 2 is a real failure.
case "$BUILD_RC" in
  0) echo "buildgreeks finished: every requested year is published" ;;
  2) echo "buildgreeks interrupted (rc=2): checkpoints are in place for" \
          "any year still in flight; fire the launch workflow again to resume" ;;
  *) echo "buildgreeks failed with rc=$BUILD_RC" ;;
esac
exit $BUILD_RC
