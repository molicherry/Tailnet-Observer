#!/bin/sh
# Run only in a disposable container with a loopback-only network.
set -eu
umask 077
cd /lab
export GOMAXPROCS=2 HOME=/lab TMPDIR=/lab
test -d /sys/class/net/lo
scenario=${1:-immediate}
case "$scenario" in
  immediate) target=TestIsolatedInboundPeer ;;
  stock) target=TestIsolatedInboundStock ;;
  meta) target=TestIsolatedInboundMeta ;;
  hook) target=TestIsolatedInboundHook ;;
  both) target=TestIsolatedInboundBoth ;;
  traffic) target=TestIsolatedInboundTraffic ;;
  steady|steady-on|wait-0|wait-3|wait-5|wait-10|wait-15|wait-30|ack|grace|held|on-off|off-on|on-on|cycle|cycle-used|cycle-switch|stock-start|meta-start|hook-start|\
  profile|profile-held|profile-target|profile-switch|profile-repeat|\
  next-port|next-reverse|next-same|timing|timing-online|timing-1|timing-3|timing-5|settle|settle-long|settle-switch|stock-settle|meta-settle|hook-settle)
    target=TestIsolatedInboundExperiment
    export LAB_VARIANT="$scenario" ;;
  *) exit 2 ;;
esac
echo "scenario=$scenario"
set -- /sys/class/net/*
test "$#" -eq 1
case "$scenario" in
  meta|meta-start|meta-settle|hook|hook-start|hook-settle) set -- caller.test "${scenario%%-*}.test" ;;
  stock|stock-start|stock-settle) set -- caller.test ;;
  *) set -- caller.test inbound.test ;;
esac
for f in "$@"; do
  test -f "$f" && test ! -L "$f" && test -x "$f"
done
result=0
./caller.test -test.v -test.timeout=90s -test.run="^${target}$" >run.log 2>&1 || result=$?
# Emit only fixed names, counts, and durations. Do not expose raw output
# from any core, panic, status object, or temporary control service.
awk -v mode="$scenario" -v result="$result" '
  BEGIN {
    steady=(mode=="steady" || mode=="steady-on")
    settle=(mode ~ /^(settle|settle-long|settle-switch|stock-settle|meta-settle|hook-settle)$/)
    cycle=(settle || mode=="cycle" || mode=="cycle-used" || mode=="cycle-switch")
    holding=(mode=="held" || mode=="profile-target")
    profile=(mode ~ /^profile($|-(held|switch|target|repeat)$)/)
    continuing=(mode=="profile-held")
    timing=(mode ~ /^(timing|timing-online|timing-1|timing-3|timing-5)$/)
    rounds=steady ? 1 : (cycle ? (mode=="settle-long" ? 201 : 51) : 2)
    requests=steady ? 100 : ((cycle && mode!="cycle-used") ? 2 : 4)
    if (profile) {
      rounds=(mode=="profile-repeat" ? 51 : (mode=="profile-switch" ? 4 : 2))
      requests=2*rounds+(continuing ? 2 : 0)
    }
    bytes=4096*requests
    summary="rounds=" rounds " rules=2 nodes=2 distinct_outbound_nodes=1 requests=" requests " tx_bytes=" bytes " rx_bytes=" bytes
  }
  /^PASS$/ {passed++; next}
  /panic: test timed out/ {print "deadline_exceeded"; next}
  $1 !~ /^caller_test[.]go:[0-9]+:$/ {next}
  { $1="fixture" }
  /^fixture LAB first_tsmp_ms=[0-9]+$/ { print $3; traffic++ }
  /^fixture LAB overlay_round=[0-9]+ rule=[01] verified_bytes=4096$/ {
    matches[$3 " " $4]++
    rows++
    if (result!=0 && !steady) print $3,$4,$5
  }
  /^fixture LAB first_port_round=[0-9]+ dial_ms=[0-9]+$/ {
    first[$3]++
    if (profile) {
      ms=substr($4,9)+0
      if (ms>=12000) bad++
      if ($3!="first_port_round=0" && ms>longest) longest=ms
    }
    if (!steady || $3=="first_port_round=0" || $3=="first_port_round=49") print $3,$4
  }
  /^fixture LAB handoffs=[0-9]+ transport=preserved shutdown=verified$/ {
    if ($3!="handoffs=" (rounds-1)) bad++
    handoffs++
    print $3,$4,$5
  }
  /^fixture LAB continued_rule=[01] verified_bytes=4096$/ {
    continued[$3]++
    print $3,$4
  }
  /^fixture LAB (handshake_ms|quiet_ms|gap_ms|next_dial_ms|same_dial_ms)=[0-9]+$/ {print $3}
  /^fixture LAB peer_online=(true|false) prior_age_ms=(-1|[0-9]+) current_handshake_ms=(-1|[0-9]+)$/ {peer++; print $3,$4,$5}
  /^fixture LAB caller_ms=[0-9]+ tx=[0-9]+ rx=[0-9]+ retrans=[0-9]+$/ {caller++; print $3,$4,$5,$6}
  /^fixture LAB receiver_tx=[0-9]+ rx=[0-9]+ retrans=[0-9]+$/ {receiver++; print $3,$4,$5}
  /^fixture LAB same_port=verified first_accepts=1 second_accepts=1 bytes_each=4096 released=true$/ {print $3,$4,$5,$6,$7}
  /^fixture LAB next_port=verified prior_accepts=0 prior_bytes=0 second_bytes=4096 released=true$/ {print $3,$4,$5,$6,$7}
  /^fixture LAB deadline=(true|false) probes=false$/ {print $3,$4}
  /^fixture LAB idle_ms=[0-9]+ fd=[0-9]+ goroutines=[0-9]+ heap=[0-9]+$/ {idle++; print $3,$4,$5,$6}
  /^fixture LAB held_rule=[01] verified_bytes=4096$/ { sent[$3]++; print $3,$4 }
  /^fixture LAB held_backend=closed active=0 listeners=0$/ { released++; print $3,$4,$5 }
  /^fixture LAB old_rule=[01] end=(eof|reset|timeout|data|other)$/ {
    if ($4=="end=eof" || $4=="end=reset") ended[$3]++
    print $3,$4
  }
  /^fixture LAB closed=[0-9]+ fd=[0-9]+ goroutines=[0-9]+ heap=[0-9]+$/ {
    samples++
    if ($3 != "closed=" samples) bad++
    if (samples==1 || samples%10==0 || samples==rounds) print $3,$4,$5,$6
  }
  /^fixture LAB inbound=pass / {
    line=$0
    sub(/^.* LAB inbound=pass /,"",line)
    if (line==summary) summaries++
  }
  /^fixture LAB map=(true|false) engine=(true|false) magicsock=(true|false) new_handshake=(true|false)$/ {print $3,$4,$5,$6}
  /^fixture LAB deadline=(true|false) disco=(true|false) tsmp=(true|false)$/ {print $3,$4,$5}
  /missing fixture traffic$/ {print "no_fixture_traffic"}
  /^fixture lab stage=(spawn|construct|start|handoff|rules-closed|identity|ready|drain|close|released|complete) rounds=[0-9]+ nodes=[0-9]+$/ {print $3,$4,$5}
  /^fixture overlay dial round=[0-9]+ rule=[01]$/ {print "failed_dial",$4,$5}
  /overlay payload or EOF$/ {print "payload_or_eof_failed"}
  /stock round receipt$/ {print "receipt_failed"}
  /test peer failed to start$/ {print "caller_start_failed"}
  /caller identity after restart$/ {print "caller_identity_failed"}
  END {
    if (profile) {
      for (i=0;i<rounds;i++) if (first["first_port_round=" i]!=1) bad++
    }
    for (j=0;j<2;j++) {
      if (continued["continued_rule=" j]+0!=continuing) bad++
      if (holding && (sent["held_rule=" j]!=1 || ended["old_rule=" j]!=1)) bad++
      for (i=0;i<(steady ? 50 : rounds);i++) {
        if ((cycle && i<rounds-1 && !(mode=="cycle-used" && i==0)) || (holding && i==0)) continue
        if (matches["overlay_round=" i " rule=" j]!=1) bad++
      }
    }
    if (result!=0 || bad || summaries!=1 || passed!=1 || handoffs+0!=profile ||
        peer+0!=timing || receiver+0!=timing || (caller>0)!=timing || caller>32 ||
        rows!=requests-(holding || continuing ? 2 : 0) || released+0!=holding ||
        samples+0!=(cycle ? rounds : 0) || idle+0!=(settle ? 6 : 0) || traffic+0!=(mode=="traffic")) {
      print "LAB inbound=failed verified_replies=" rows+0
      exit 1
    }
    if(mode=="immediate")
      print "LAB inbound=pass",summary
    else if(profile)
      print "LAB profile=pass",summary,"max_reload_dial_ms=" longest+0
    else {
      sub(/ distinct_outbound_nodes=1/,"",summary)
      print "LAB comparison=pass",summary
    }
  }
' run.log
