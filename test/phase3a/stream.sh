#!/bin/sh
# Closed, loopback-only lab. Each row of this balanced order contains
# all four programs/modes once and each predecessor exactly once per cycle.
set -eu
umask 077
cd /lab
export GOMAXPROCS=2 TMPDIR=/lab HOME=/lab
test -d /sys/class/net/lo
order=${1:-0}
set -- /sys/class/net/*
test "$#" -eq 1
for program in stock.test full.test; do
  test -f "$program" && test ! -L "$program" && test -x "$program"
done
kind=stream
size=268435456
target=TestSustainedTransport
timeout=65s
case "$order" in
  1) set -- stock off blocked read ;;
  2) set -- off read stock blocked ;;
  3) set -- read blocked off stock ;;
  4) set -- blocked stock read off ;;
  periodic-stock|periodic-off|periodic-read)
    # Keep each timed run in its own container. Include the entire next
    # fixed 30-second sampling period in the measured workload.
    kind=periodic
    size=2147483648
    target=TestPeriodicTransport
    timeout=100s
    set -- "${order#periodic-}"
    ;;
  *) exit 2 ;;
esac
for mode in "$@"; do
  program=./full.test
  if [ "$mode" = stock ]; then program=./stock.test; fi
  if ! LAB_MODE="$mode" "$program" -test.v -test.timeout="$timeout" -test.run="^${target}$" >stream.log 2>&1; then
    echo "stream_failed=$mode"
    awk '$1 ~ /^transport_test[.]go:[0-9]+:$/ {print "source=" $1}
         /panic: test timed out/ {print "deadline_exceeded"}' stream.log
    exit 1
  fi
  awk -v mode="$mode" -v kind="$kind" -v size="$size" '
    /^PASS$/ {passed++; next}
    $1 ~ /^transport_test[.]go:[0-9]+:$/ && $2=="LAB" && $3==kind "=" mode && NF==(kind=="stream" ? 10 : 11) &&
    $4=="bytes_each=" size && $5~/^elapsed_us=[1-9][0-9]*$/ && $6~/^samples=[0-9]+$/ &&
    $7~/^path=(unobserved|(direct_ipv4|direct_ipv6|derp|peer_relay)([+](direct_ipv4|direct_ipv6|derp|peer_relay))*)$/ &&
    $8~/^before=(v4|v6|unknown)$/ && $9~/^after=(v4|v6|unknown)$/ && $10=="procs=2" {
      if ((mode=="off" || mode=="stock") && ($6!="samples=0" || $7!="path=unobserved")) exit 1
      if (mode=="read" && ($6=="samples=0" || $6=="samples=1" || $7=="path=unobserved")) exit 1
      if (mode=="blocked" && ($6!="samples=1" || $7=="path=unobserved")) exit 1
      if (kind=="periodic") {
        if (substr($5,12)+0<30000000 || $11!~/^read_span_ms=[0-9]+$/) exit 1
        if (mode=="read" ? substr($11,14)+0<30000 : $11!="read_span_ms=0") exit 1
        print $3,$4,$5,$6,$7,$8,$9,$10,$11
      } else {
        print $3,$4,$5,$6,$7,$8,$9,$10
      }
      rows++
    }
    END { if (rows!=1 || passed!=1) exit 1 }
  ' stream.log
done
echo "${kind}_order=$order complete=$#"
