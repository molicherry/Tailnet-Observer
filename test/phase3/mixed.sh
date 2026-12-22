#!/bin/sh
# Synthetic, isolated Linux control for the Windows mixed tests.
# Never send the Go log or child process output outside the private tmpfs.
set -eu
umask 077
cd /lab
case "$1" in
  tcp) test_name=TestMixedPipeline ;;
  pipe) test_name=TestMixedPipePipeline ;;
  *) exit 2 ;;
esac
test -d /sys/class/net/lo
set -- /sys/class/net/*
test "$#" -eq 1
test -x ./mixed.test && test ! -L ./mixed.test
export HOME=/lab TMPDIR=/lab GOMAXPROCS=2
rc=0
./mixed.test -test.v -test.timeout=6m -test.run="^$test_name$" >mixed.log 2>&1 || rc=$?
awk -v target="$test_name" -v rc="$rc" '
  $0=="=== RUN   " target {started++; next}
  $1=="---" && $2=="PASS:" && $3==target {finished++; next}
  /^PASS$/ {passed++; next}
  /panic: test timed out/ {print "timer_expired"; next}
  $1 !~ /^(connection|passive|worker|recovery|meter_linux|mixed)_test[.]go:[0-9]+:$/ {next}
  {
    src=$1
    sub(/^[[:space:]]*[^[:space:]]+[[:space:]]+/, "")
  }
  /^elapsed=[0-9hms.]+ sampled_each=[0-9]+ committed=[0-9]+ pending=[0-9]+ http_B=[0-9]+ combined_rss_B=[0-9]+ combined_cpu_pct=[0-9.]+$/ {
    print
    frames++
    expected=(frames==3 || frames==6) ? 2 : 0
    if ($2!="sampled_each=" frames || $3!="committed=" (frames*10-expected) || $4!="pending=" expected) bad++
    next
  }
  /^writer=[0-9] drained=1 recovered_after=[0-9hms.]+ including_live_sample=true$/ {
    print
    recovered[$1]++
    next
  }
  /^writer=[0-9] connects=[0-9]+ errors=[0-9]+ os_timeout=[0-9]+ deadlines=[0-9]+ slow_connects=[0-9]+ worst_ms=[0-9]+ challenges=[0-9]+ registrations=[0-9]+ uploads=[0-9]+$/ {
    print
    connects[$1]++
    next
  }
  /^writer=[0-9] mode=agent-(full|embedded) committed=8 blocked=[0-9]+ http_B=[0-9]+$/ {
    print
    writers[$1]++
    next
  }
  /^writer=[0-9] mode=agent-(full|embedded) committed=[0-9]+ blocked=[0-9]+ http_B=[0-9]+$/ {print; bad++; next}
  /^writer=[0-9] pending while online=[0-9]+$/ {print; bad++; next}
  /^(unexpected route state|unexpected mode handshake|stale or mismatched final sample) [0-9]$/ {print; bad++; next}
  /^writer=[0-9] (discontinuous replay|replay counters) direction=([1-9]|10)$/ {print; bad++; next}
  /^mixed verified writers=10 directions=100 committed=80 intervals=700 pending=0 peak_combined_checkpoint_rss_B=[0-9]+$/ {
    print
    verified++
    next
  }
  {print "unexpected_source=" src; bad++}
  END {
    for (i=0;i<10;i++) {
      id="writer=" i
      if (writers[id]!=1 || connects[id]!=1 || recovered[id]+0!=(i<4)) bad++
    }
    if (rc!=0 || bad || started!=1 || finished!=1 || passed!=1 || frames!=8 || verified!=1) {
      print "failed=" target
      exit 1
    }
    print "passed=" target
  }
' mixed.log
