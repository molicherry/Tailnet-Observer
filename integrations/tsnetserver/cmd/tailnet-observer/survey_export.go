package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/relayprobe"
	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
)

const pairFlag = "--pair="

func parseSurveyTargets(fields []string) (string, []string, bool) {
	var code string
	if len(fields) > 0 && strings.HasPrefix(fields[0], pairFlag) {
		code = strings.TrimPrefix(fields[0], pairFlag)
		if !relaysurvey.ValidCode(code) {
			return "", nil, false
		}
		fields = fields[1:]
	}
	return code, fields, len(fields) > 0 && len(fields) <= relaysurvey.MaxSites
}

// References are only for correlating these two voluntary exports. No
// identifier, address or public comparison code is printed. They provide no
// authentication and cannot be used to authorize any network operation.
func shareSurvey(out io.Writer, a action, p relayprobe.Plan, r relaysurvey.Report) error {
	code, targets, ok := parseSurveyTargets(strings.Split(a.value, " "))
	if !ok || a.name != "survey" || !p.Valid() || len(p.Sites) != len(targets) || len(r.Sites) != len(targets) {
		return errInput
	}
	if code == "" {
		return nil
	}
	ids := make([]string, len(p.Sites))
	for i, s := range p.Sites {
		if targets[i] != s.IPv4.String() {
			return errInput
		}
		ids[i] = s.Node
	}
	data, ok := r.Compare(code, p.Network, p.Self, ids)
	if !ok {
		return errInput
	}
	if _, e := fmt.Fprintln(out, "仅复制以下一行到私有中继页面。记录可在本轮关联设备，不能证明身份。"); e != nil {
		return e
	}
	return json.NewEncoder(out).Encode(data)
}
