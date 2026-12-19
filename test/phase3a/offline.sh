#!/bin/sh
# Only runs inside the offline Linux lab. All logs and state die with /lab.
set -eu
umask 077
cd /lab
export GOMAXPROCS=2 TMPDIR=/lab HOME=/lab
for bin in stock.test full.test replay.test; do
  test -f "./$bin" && test ! -L "./$bin"
done
run_case() {
  label=$1
  shift
  if "$@" >run.log 2>&1; then
    grep -E '(LAB (mode=|writers=)|^BenchmarkFullSnapshot-|^PASS$)' run.log
  else
    echo "LAB_FAIL case=$label"
    # Do not export node state, service logs or payloads on error.
    awk '/--- FAIL:/ {print "failed_test=" $3}
         /transport_test.go:[0-9]+:|full_(load|recovery)_test.go:[0-9]+:/ {print "source=" $1}
         /panic: test timed out/ {print "deadline_exceeded"}' run.log
    return 1
  fi
}
case "${1:-all}" in
  replay|all)
    run_case replay ./replay.test -test.timeout=100s -test.v -test.run='^TestFull' -test.bench='^BenchmarkFullSnapshot$' -test.benchmem -test.benchtime=1s
    ;;
  transport) ;;
  *) exit 2 ;;
esac
if [ "${1:-all}" = replay ]; then exit 0; fi
for mode in stock off read blocked; do
  export LAB_MODE="$mode"
  bin=full.test
  if [ "$mode" = stock ]; then bin=stock.test; fi
  run_case "$mode" "./$bin" -test.timeout=65s -test.run='^TestTransport$'
done
