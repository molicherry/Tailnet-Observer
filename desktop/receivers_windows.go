package main

import (
	"context"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

type monitorIntent struct {
	target   windowsfull.MonitorTarget
	selected windowsfull.ReceiverOption
}

func (i monitorIntent) current(now, was controlState) bool {
	return now.same(was) && (i.target.Receiver == [32]byte{} ||
		now.surveyNetwork == was.surveyNetwork && slices.Contains(now.receivers, i.selected))
}

// An explicit Configure action always offers the address form. The
// installer's one-time handoff and Start can offer discovery on first use.
// Never infer a missing destination from an error or a startup preference.
func (d *Desktop) confirmMonitor(ctx context.Context, selection *observation, action string) (monitorIntent, string) {
	var intent monitorIntent
	manual := action == "monitor-configure"
	setup := manual && d.setup
	if manual || action == "monitor-start" {
		// The installer only selects the page. Respect the user's explicit
		// manual choice even when this is the first click on that page.
		d.setup = false
	}
	if action == "monitor-start" && selection.canConfigure && !selection.canRenew &&
		selection.startup.label() == "" && d.monitor.find != nil {
		check, cancel := context.WithTimeout(ctx, 8*time.Second)
		now, api, err := d.actions.read(check)
		cancel()
		if err != nil || api == nil || !now.same(selection.state) || now.state != "Running" ||
			now.surveyNetwork != selection.state.surveyNetwork || ctx.Err() != nil || time.Since(selection.at) > observationLifetime {
			return intent, "refresh"
		}
		found, err := d.monitor.find(ctx, now)
		if err != nil || ctx.Err() != nil {
			return intent, "receiver-check"
		}
		if !found.Existing {
			option, enterAddress, err := d.monitor.chooseReceiver(ctx, now.receivers, found)
			if err != nil {
				return intent, "receiver-check"
			}
			if !enterAddress {
				if option == (windowsfull.ReceiverOption{}) {
					return intent, "cancelled"
				}
				target := windowsfull.MonitorTarget{IP: option.IP, Receiver: option.Pin}
				if option.Pin == [32]byte{} || !target.Valid() {
					return intent, "refresh"
				}
				return monitorIntent{target: target, selected: option}, ""
			}
			manual = true
		}
	}
	var ok bool
	var err error
	if manual {
		if d.monitor.configure == nil {
			return intent, "unavailable"
		}
		target, accepted, formErr := d.monitor.configure(ctx, setup, selection.canRenew)
		if accepted && (!target.Valid() || target.Discover || target.Receiver != [32]byte{} ||
			target.Startup.Mode != 0 || target.Focus != "" || target.Renew && !selection.canRenew) {
			return intent, "unavailable"
		}
		intent.target, ok, err = target, accepted, formErr
	} else {
		ok, err = d.actions.confirm(ctx, prompt(action, ""))
	}
	if err != nil {
		return monitorIntent{}, "unavailable"
	}
	if !ok {
		return monitorIntent{}, "cancelled"
	}
	return intent, ""
}

func installedReceivers(ctx context.Context, state controlState) (windowsfull.ReceiverResult, error) {
	if _, err := activeWindow(ctx); err != nil {
		return windowsfull.ReceiverResult{}, errControl
	}
	return readReceivers(ctx, state, installedMonitor)
}

// Discovery uses a one-shot worker, never the lifetime or event decoder of
// an active collector. A short frame (including an older worker's status)
// is not an empty configuration.
func readReceivers(ctx context.Context, state controlState, run monitorStart) (windowsfull.ReceiverResult, error) {
	check, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var frame [windowsfull.ReceiverFrameSize]byte
	n := 0
	err := run(check, state, windowsfull.MonitorTarget{Discover: true}, func(b byte) bool {
		if n >= len(frame) {
			n++
			return false
		}
		frame[n] = b
		n++
		return true
	})
	if err != nil || n != len(frame) || check.Err() != nil {
		return windowsfull.ReceiverResult{}, errMonitor
	}
	return windowsfull.ReadReceivers(frame[:])
}

// Join only proof results that are unambiguous in the foreground user's
// own current list. Unverified devices are available by explicit choice for
// servers that use the host's Tailnet name.
func receiverRequest(options []windowsfull.ReceiverOption, result windowsfull.ReceiverResult) (choiceRequest, []windowsfull.ReceiverOption, error) {
	if _, err := result.Frame(); err != nil || result.Existing {
		return choiceRequest{}, nil, errMonitor
	}
	q := choiceRequest{title: "选择同步服务器", accept: "申请同步", receiver: true,
		intro: "未自动找到服务器。请选择已知服务器，获批后上报节点和链路。"}
	switch len(result.Verified) {
	case 0:
	case 1:
		q.suggest = true
		q.intro = "已找到服务器。请核对设备和地址，获批后上报节点和链路。"
	default:
		q.intro = "找到多台服务器。请选择信任的设备，获批后上报节点和链路。"
	}
	var ordered []windowsfull.ReceiverOption
	var seen [][32]byte
	for _, o := range options {
		if !slices.Contains(result.Verified, o.Pin) {
			continue
		}
		if !o.Hint || slices.Contains(seen, o.Pin) {
			return choiceRequest{}, nil, errMonitor
		}
		seen = append(seen, o.Pin)
		ordered = append(ordered, o)
	}
	if len(ordered) != len(result.Verified) {
		return choiceRequest{}, nil, errMonitor
	}
	for _, o := range options {
		if len(ordered) >= 512 {
			break
		}
		if !slices.Contains(result.Verified, o.Pin) {
			ordered = append(ordered, o)
		}
	}
	for i, o := range ordered {
		status := "在线设备 · 提交时验证"
		if i < len(result.Verified) {
			status = "Observer 已响应"
		}
		q.items = append(q.items, choiceItem{title: o.Name, note: status + "  ·  " + o.IP.String() + ":8080"})
	}
	return q, ordered, nil
}

func (m *desktopMonitor) chooseReceiver(ctx context.Context, options []windowsfull.ReceiverOption, found windowsfull.ReceiverResult) (windowsfull.ReceiverOption, bool, error) {
	var none windowsfull.ReceiverOption
	q, ordered, err := receiverRequest(options, found)
	if err != nil || ctx.Err() != nil || m.pick == nil {
		return none, false, errMonitor
	}
	if len(ordered) == 0 {
		return none, true, nil
	}
	index, err := m.pick(ctx, q)
	if err != nil || ctx.Err() != nil || index < manualReceiver || index >= len(ordered) {
		return none, false, errMonitor
	}
	if index < 0 {
		return none, index == manualReceiver, nil
	}
	return ordered[index], false, nil
}
