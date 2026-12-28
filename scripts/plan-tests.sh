#!/usr/bin/env bash

# Runs the plan-check tests, split over several processes that run at the same
# time. Inside one process they run one after another, because each test sets
# environment variables, and that leaves most of the machine idle.
#
# Set PLAN_TEST_PROCESSES to change the number of processes.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../internal/provider"

processes=${PLAN_TEST_PROCESSES:-4}
if [[ ! $processes =~ ^[1-9][0-9]*$ ]]; then
    echo "PLAN_TEST_PROCESSES must be a whole number above 0, not \"$processes\"." >&2
    exit 1
fi

# The plan-check tests need no token. With one set, the setup for the
# acceptance tests could create a real application (see testAccHoldRepository).
unset LARAVEL_CLOUD_API_TOKEN

work=$(mktemp -d)
pids=()

# Also stops the tests when the script is interrupted: processes started in
# the background ignore Ctrl-C.
cleanup() {
    if [[ ${#pids[@]} -gt 0 ]]; then
        kill "${pids[@]}" 2>/dev/null || true
    fi
    rm -rf "$work"
}
trap cleanup EXIT

go test -c -o "$work/provider.test" .

# grep fails, and the script with it, if there are no tests to run.
"$work/provider.test" -test.list 'Plan$' | grep '^Test' > "$work/tests"
echo "==> Running $(grep -c . "$work/tests") plan-check tests in $processes processes..."

for ((i = 0; i < processes; i++)); do
    names=$(awk -v n="$processes" -v i="$i" 'NR % n == i' "$work/tests" | paste -s -d '|' -)
    TF_ACC=1 "$work/provider.test" -test.run "^($names)\$" -test.timeout 10m > "$work/$i.log" 2>&1 &
    pids+=($!)
done

# Each log is printed whole, so failures from different processes don't mix.
failed=0
for ((i = 0; i < processes; i++)); do
    wait "${pids[i]}" || failed=1
    echo "==> Process $((i + 1)) of $processes"
    cat "$work/$i.log"
done
pids=()

exit "$failed"
