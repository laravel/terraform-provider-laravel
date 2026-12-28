#!/usr/bin/env bash

# Runs the plan-check tests, split over several processes that run at the same
# time. Inside one process they run one after another, because each test sets
# environment variables, and that leaves most of the machine idle.
#
# Set PLAN_TEST_PROCESSES to change the number of processes.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../internal/provider"

processes=${PLAN_TEST_PROCESSES:-4}
if [[ ! $processes =~ ^[1-9][0-9]?$ ]]; then
    echo "PLAN_TEST_PROCESSES must be a whole number from 1 to 99, not \"$processes\"." >&2
    exit 1
fi

# The plan-check tests need no token. With one set, the setup for the
# acceptance tests could create a real application (see testAccHoldRepository).
unset LARAVEL_CLOUD_API_TOKEN

work=$(mktemp -d)
pids=()

# When the script is interrupted, this also stops the tests, each with the
# Terraform process it is running.
cleanup() {
    local pid
    for pid in $(jobs -pr); do
        kill -- "-$pid" 2>/dev/null || true
    done
    rm -rf "$work"
}
trap cleanup EXIT

go test -c -o "$work/provider.test" .

# grep fails, and the script with it, if there are no tests to run.
"$work/provider.test" -test.list 'Plan$' | grep '^Test' > "$work/tests"
echo "==> Running $(grep -c . "$work/tests") plan-check tests in $processes processes..."

# set -m gives each of them a process group of its own, for cleanup to stop.
set -m
for ((i = 0; i < processes; i++)); do
    names=$(awk -v n="$processes" -v i="$i" 'NR % n == i' "$work/tests" | paste -s -d '|' -)
    TF_ACC=1 "$work/provider.test" -test.run "^($names)\$" -test.timeout 10m \
        < /dev/null > "$work/$i.log" 2>&1 &
    pids+=($!)
done
set +m

# Each log is printed whole, so failures from different processes don't mix.
failed=0
for ((i = 0; i < processes; i++)); do
    wait "${pids[i]}" || failed=1
    echo "==> Process $((i + 1)) of $processes"
    cat "$work/$i.log"
done

exit "$failed"
