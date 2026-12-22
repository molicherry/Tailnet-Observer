package windowsfull

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const MaxTrialState = 8 << 20

// Fixed categories only. Never attach file paths, the raw JSON error, a
// registry value or a profile identifier to a user-visible failure.
var (
	ErrStateDirectory   = errors.New("unverified original state directory")
	ErrStateAccess      = errors.New("cannot read original state")
	ErrStatePermissions = errors.New("unverified original state permissions")
	ErrStateFormat      = errors.New("unrecognized original state envelope")
	ErrStateProfile     = errors.New("missing original profile or profile index")
	ErrStateStartup     = errors.New("missing unattended startup entry")
	ErrStatePolicy      = errors.New("cannot verify original state protection policy")
	ErrStateMismatch    = errors.New("state protection does not match machine policy")
	ErrUnattendedOff    = errors.New("original unattended mode is off")
	ErrUnattendedQuery  = errors.New("cannot verify current original unattended mode")
)

// StateGuidance is also used by the signed launcher before any staging.
// Never show an underlying OS, JSON or file error to the operator.
func StateGuidance(err error) string {
	switch {
	case errors.Is(err, ErrUnattendedOff):
		return "原版未开启无人值守。保留原节点需要此设置，退出 Windows 后设备仍会保持连接。若接受，请在原版 Tailscale 设置中勾选 Run unattended，然后重新检查。向导不会代为修改。"
	case errors.Is(err, ErrUnattendedQuery):
		return "未能向原版服务核实无人值守。请确认原版已登录且连接正常，稍后重新检查。"
	case errors.Is(err, ErrStateStartup):
		return "没有找到原版无人值守启动项。请在 Tailscale 设置中检查 Run unattended。启用后，退出 Windows 仍会保持连接。只有接受此行为时才开启，然后重新检查。"
	case errors.Is(err, ErrStateProfile):
		return "原版的登录配置或索引不完整。请先在原版确认所需账号已登录、设备在线，再重新检查。"
	case errors.Is(err, ErrStateDirectory):
		return "未能核对原版状态目录的位置或访问权限。请保留目录及原有权限，用管理员身份核对原版安装。"
	case errors.Is(err, ErrStatePermissions):
		return "原版状态文件权限或链接检查未通过。请保留原版，不要更改权限、复制或覆盖文件。"
	case errors.Is(err, ErrStateAccess):
		return "未能完整读取原版状态文件。请确认原版运行正常，待原版更新或写入结束后重新检查。"
	case errors.Is(err, ErrStateFormat):
		return "未能识别原版状态文件的外层格式。请保留原版和现有文件，不要尝试转换状态。"
	case errors.Is(err, ErrStatePolicy):
		return "未能读取原版的设备状态保护策略。请由管理员核对策略，勿改注册表或关闭保护。"
	case errors.Is(err, ErrStateMismatch):
		return "原版状态格式与当前设备保护策略不一致。请保留原版，让管理员核对状态保护策略。不要关闭 TPM 或强行转换。"
	default:
		return "未能确认原版状态及交接记录一致。请保留原版和备份，先检查当前迁移阶段。"
	}
}

// Only inspect the envelope and whether individual values are non-empty.
// Never decode a profile, unwrap a TPM object or infer permissions from it.
type opaqueState bool

func (v *opaqueState) UnmarshalJSON(data []byte) error {
	if len(data) < 2 || data[0] != '"' {
		return ErrStateFormat
	}
	*v = len(data) > 2
	return nil
}

// StateEnvelope recognizes the fixed formats accepted by the recovery
// protocol. The empty kind always blocks handoff.
func StateEnvelope(data []byte, requireProfile bool) string {
	kind, err := describeEnvelope(data, requireProfile)
	if err != nil {
		return ""
	}
	return kind
}

func describeEnvelope(data []byte, requireProfile bool) (string, error) {
	if len(data) == 0 || len(data) > MaxTrialState {
		return "", ErrStateFormat
	}
	d := json.NewDecoder(bytes.NewReader(data))
	tok, err := d.Token()
	if err != nil || tok != json.Delim('{') {
		return "", ErrStateFormat
	}
	fields := map[string]bool{}
	for d.More() {
		key, e := d.Token()
		name, ok := key.(string)
		if e != nil || !ok || name == "" || len(name) > 1024 || len(fields) >= 4096 {
			return "", ErrStateFormat
		}
		if _, seen := fields[name]; seen {
			return "", ErrStateFormat
		}
		if name == "key" {
			if t, e := d.Token(); e != nil || t != json.Delim('{') {
				return "", ErrStateFormat
			}
			keys := map[string]bool{}
			for d.More() {
				part, e := d.Token()
				k, ok := part.(string)
				var value opaqueState
				if e != nil || !ok || k != "Private" && k != "Public" || keys[k] || d.Decode(&value) != nil || !bool(value) {
					return "", ErrStateFormat
				}
				keys[k] = true
			}
			if t, e := d.Token(); e != nil || t != json.Delim('}') || len(keys) != 2 {
				return "", ErrStateFormat
			}
			fields[name] = true
		} else {
			var value opaqueState
			if d.Decode(&value) != nil {
				return "", ErrStateFormat
			}
			fields[name] = bool(value)
		}
	}
	if t, e := d.Token(); e != nil || t != json.Delim('}') {
		return "", ErrStateFormat
	}
	if _, e := d.Token(); e != io.EOF {
		return "", ErrStateFormat
	}
	if len(fields) == 3 && fields["key"] && fields["nonce"] && fields["data"] {
		return "tpm", nil
	}
	for _, k := range []string{"key", "nonce", "data"} {
		if _, ok := fields[k]; ok {
			return "", ErrStateFormat
		}
	}
	if !fields["_machinekey"] {
		return "", ErrStateFormat
	}
	if requireProfile {
		if !fields["_profiles"] {
			return "", ErrStateProfile
		}
		profile := false
		for k, present := range fields {
			if present && strings.HasPrefix(k, "profile-") && len(k) > len("profile-") {
				profile = true
				break
			}
		}
		if !profile {
			return "", ErrStateProfile
		}
		if !fields["server-mode-start-key"] {
			return "", ErrStateStartup
		}
	}
	return "file", nil
}

// MatchesStatePolicy rejects implicit storage conversions.
func MatchesStatePolicy(kind string, sealed bool) bool {
	return kind == "file" && !sealed || kind == "tpm" && sealed
}

// Mirror the fixed upstream machine policy lookup order. Reject an
// unreadable policy rather than letting a provider migration decide.
func encryptedStatePolicy(ctx context.Context) (bool, error) {
	for _, path := range []string{`SOFTWARE\Policies\Tailscale`, `SOFTWARE\Tailscale IPN`} {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, ErrStatePolicy
		}
		value, _, err := k.GetIntegerValue("EncryptState")
		if k.Close() != nil {
			return false, ErrStatePolicy
		}
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		return value != 0, err
	}
	return false, ctx.Err()
}

func inspectPreservedState(ctx context.Context, data []byte, policy func(context.Context) (bool, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	kind, err := describeEnvelope(data, true)
	if err != nil {
		return err
	}
	sealed, err := policy(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return ErrStatePolicy
	}
	if !MatchesStatePolicy(kind, sealed) {
		return ErrStateMismatch
	}
	return nil
}

// ReadPreservedState reads one immutable, bounded snapshot from the original
// service. Only recovery may retain it for backup. The launcher clears the
// result immediately and never reads a state file in the public preview.
func (p TrialPaths) ReadPreservedState(ctx context.Context, admin *windows.SID) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !TrialDirectory(ctx, admin, filepath.Dir(p.OriginalState), true) {
		return nil, ErrStateDirectory
	}
	file, err := p.SharedStateFile(ctx)
	if err != nil {
		return nil, ErrStateAccess
	}
	if !TrialHandle(admin, windows.Handle(file.Fd()), false, true) {
		if file.Close() != nil {
			return nil, ErrStateAccess
		}
		return nil, ErrStatePermissions
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxTrialState+1))
	if e := file.Close(); err != nil || e != nil || len(data) == 0 || len(data) > MaxTrialState {
		clear(data)
		return nil, ErrStateAccess
	}
	if err := inspectPreservedState(ctx, data, encryptedStatePolicy); err != nil {
		clear(data)
		return nil, err
	}
	return data, nil
}
