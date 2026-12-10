// Package g05controlplane implements Phase 0 Gate G05 prototypes for official
// Tailscale control-plane HuJSON DERP Map conditional updates (ETag/If-Match/412),
// OAuth2 least-privilege scope enforcement, and P1 Headscale provider abstraction
// (PRD D02, D10, T47, T49, T58, T72, T80, AT20).
package g05controlplane

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/tailscale/hujson"
)

const (
	// MinManagedRegionID is the inclusive lower bound for user/Observer-managed
	// custom Tailscale DERP region IDs (tailcfg.DERPRegionID 900-999).
	MinManagedRegionID = 900
	// MaxManagedRegionID is the inclusive upper bound for user/Observer-managed
	// custom Tailscale DERP region IDs (tailcfg.DERPRegionID 900-999).
	MaxManagedRegionID = 999
)

var (
	// ErrInvalidRegionID indicates a DERP region ID outside the 900..999 range.
	ErrInvalidRegionID = errors.New("managed DERP region ID must be in range 900..999")
	// ErrInvalidDERPConfig indicates invalid managed DERP node or region metadata.
	ErrInvalidDERPConfig = errors.New("invalid managed DERP configuration")
	// ErrUnmanagedPolicyModified indicates an unauthorized mutation outside derpMap.regions.<id>.
	ErrUnmanagedPolicyModified = errors.New("unmanaged policy fields or comments were modified")
	// ErrRegionNotFound indicates the target managed DERP region does not exist in policy.
	ErrRegionNotFound = errors.New("managed DERP region not found in policy")
)

// ManagedDERPNode represents a single DERP server node inside a managed region.
// InsecureForTests is intentionally omitted so TLS verification cannot be disabled.
type ManagedDERPNode struct {
	Name     string `json:"Name"`
	RegionID int    `json:"RegionID"`
	HostName string `json:"HostName"`
	IPv4     string `json:"IPv4,omitempty"`
	IPv6     string `json:"IPv6,omitempty"`
	STUNPort int    `json:"STUNPort,omitempty"`
	DERPPort int    `json:"DERPPort,omitempty"`
}

// ManagedDERPRegion represents a Tailscale DERP region managed by Observer (900..999).
type ManagedDERPRegion struct {
	RegionID   int               `json:"RegionID"`
	RegionCode string            `json:"RegionCode"`
	RegionName string            `json:"RegionName"`
	Avoid      bool              `json:"Avoid,omitempty"`
	Nodes      []ManagedDERPNode `json:"Nodes"`
}

// ValidateRegionID checks that id falls strictly within 900..999.
func ValidateRegionID(id int) error {
	if id < MinManagedRegionID || id > MaxManagedRegionID {
		return fmt.Errorf("%w: got %d", ErrInvalidRegionID, id)
	}
	return nil
}

// ValidateManagedDERPRegion validates region ID bounds, required metadata,
// non-IP domain hostnames, optional IP literals, and explicit ports (1..65535).
func ValidateManagedDERPRegion(region ManagedDERPRegion) error {
	if err := ValidateRegionID(region.RegionID); err != nil {
		return err
	}
	if strings.TrimSpace(region.RegionCode) == "" || region.RegionCode != strings.TrimSpace(region.RegionCode) {
		return fmt.Errorf("%w: regionCode must be non-empty without surrounding whitespace", ErrInvalidDERPConfig)
	}
	if strings.TrimSpace(region.RegionName) == "" {
		return fmt.Errorf("%w: regionName must be non-empty", ErrInvalidDERPConfig)
	}
	if len(region.Nodes) == 0 {
		return fmt.Errorf("%w: region %d must define at least one node", ErrInvalidDERPConfig, region.RegionID)
	}

	seenNames := make(map[string]struct{}, len(region.Nodes))
	for i, node := range region.Nodes {
		if strings.TrimSpace(node.Name) == "" || node.Name != strings.TrimSpace(node.Name) {
			return fmt.Errorf("%w: node[%d].Name must be non-empty without surrounding whitespace", ErrInvalidDERPConfig, i)
		}
		if _, dup := seenNames[node.Name]; dup {
			return fmt.Errorf("%w: duplicate node name %q in region %d", ErrInvalidDERPConfig, node.Name, region.RegionID)
		}
		seenNames[node.Name] = struct{}{}

		if node.RegionID != region.RegionID {
			return fmt.Errorf("%w: node[%d].RegionID (%d) does not match region.RegionID (%d)", ErrInvalidDERPConfig, i, node.RegionID, region.RegionID)
		}
		if err := validateDERPHostname(node.HostName); err != nil {
			return fmt.Errorf("%w: node[%d].HostName: %w", ErrInvalidDERPConfig, i, err)
		}
		if node.IPv4 != "" && node.IPv4 != "none" {
			addr, err := netip.ParseAddr(node.IPv4)
			if err != nil || !addr.Is4() {
				return fmt.Errorf("%w: node[%d].IPv4 %q must be a valid IPv4 address or \"none\"", ErrInvalidDERPConfig, i, node.IPv4)
			}
		}
		if node.IPv6 != "" && node.IPv6 != "none" {
			addr, err := netip.ParseAddr(node.IPv6)
			if err != nil || !addr.Is6() {
				return fmt.Errorf("%w: node[%d].IPv6 %q must be a valid IPv6 address or \"none\"", ErrInvalidDERPConfig, i, node.IPv6)
			}
		}
		if node.STUNPort < 1 || node.STUNPort > 65535 {
			return fmt.Errorf("%w: node[%d].STUNPort (%d) must be in range 1..65535", ErrInvalidDERPConfig, i, node.STUNPort)
		}
		if node.DERPPort < 1 || node.DERPPort > 65535 {
			return fmt.Errorf("%w: node[%d].DERPPort (%d) must be in range 1..65535", ErrInvalidDERPConfig, i, node.DERPPort)
		}
	}
	return nil
}

func validateDERPHostname(host string) error {
	if host == "" || host != strings.TrimSpace(host) {
		return errors.New("hostname must be non-empty without surrounding whitespace")
	}
	if len(host) > 253 {
		return errors.New("hostname exceeds 253 bytes")
	}
	if strings.ContainsAny(host, " \t\r\n/:@?#") {
		return errors.New("hostname must not contain scheme, path, port, or whitespace")
	}
	unbracketed := strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if _, err := netip.ParseAddr(unbracketed); err == nil {
		return errors.New("bare IPv4/IPv6 address is prohibited; a valid domain name is required")
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return errors.New("hostname must not have leading or trailing dots")
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return errors.New("hostname must be a valid domain name (e.g. derp.example.com)")
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return fmt.Errorf("invalid hostname label %q", label)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("hostname label %q cannot start or end with '-'", label)
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
			isDigit := c >= '0' && c <= '9'
			if !isAlpha && !isDigit && c != '-' {
				return fmt.Errorf("hostname label %q contains invalid character %q", label, c)
			}
		}
	}
	tld := labels[len(labels)-1]
	allDigits := true
	for i := 0; i < len(tld); i++ {
		if tld[i] < '0' || tld[i] > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return errors.New("top-level domain cannot be purely numeric")
	}
	return nil
}

// PatchManagedDERPRegion inserts or updates region inside derpMap.regions in rawHuJSON
// using RFC 6902 JSON Patch on the HuJSON AST, preserving all existing comments,
// trailing commas, omitDefaultRegions, unmanaged regions, and non-derpMap sections.
func PatchManagedDERPRegion(rawHuJSON []byte, region ManagedDERPRegion) ([]byte, error) {
	if err := ValidateManagedDERPRegion(region); err != nil {
		return nil, err
	}

	doc, err := hujson.Parse(rawHuJSON)
	if err != nil {
		return nil, fmt.Errorf("parse HuJSON policy: %w", err)
	}
	rootObj, ok := doc.Value.(*hujson.Object)
	if !ok {
		return nil, errors.New("policy document root must be a HuJSON object")
	}

	derpMapKey, derpMapMember := findObjectMember(rootObj, "derpMap")
	if derpMapKey == "" {
		derpMapKey = "derpMap"
	}

	var regionsKey string
	var regionsMember *hujson.ObjectMember
	if derpMapMember != nil {
		derpMapObj, ok := derpMapMember.Value.Value.(*hujson.Object)
		if !ok {
			return nil, fmt.Errorf("policy %q must be a HuJSON object", derpMapKey)
		}
		regionsKey, regionsMember = findObjectMember(derpMapObj, "regions")
		if regionsKey == "" {
			regionsKey = "regions"
		}
		if regionsMember != nil {
			if _, ok := regionsMember.Value.Value.(*hujson.Object); !ok {
				return nil, fmt.Errorf("policy %q.%q must be a HuJSON object", derpMapKey, regionsKey)
			}
		}
	} else {
		regionsKey = "regions"
	}

	idStr := strconv.Itoa(region.RegionID)
	indentUnit := detectIndentUnit(rootObj)
	rootMemberIndent := detectMemberIndent(rootObj, indentUnit)

	var op string
	var patchPath string
	var patchValue any
	var valueBaseIndent string
	var targetContainerPath string

	switch {
	case derpMapMember == nil:
		op = "add"
		patchPath = "/" + derpMapKey
		targetContainerPath = ""
		valueBaseIndent = rootMemberIndent
		patchValue = map[string]any{
			regionsKey: map[string]ManagedDERPRegion{
				idStr: region,
			},
		}
	case regionsMember == nil:
		op = "add"
		patchPath = "/" + derpMapKey + "/" + regionsKey
		targetContainerPath = "/" + derpMapKey
		derpMapObj, ok := derpMapMember.Value.Value.(*hujson.Object)
		if !ok {
			return nil, fmt.Errorf("policy %q must be a HuJSON object", derpMapKey)
		}
		valueBaseIndent = detectMemberIndent(derpMapObj, rootMemberIndent+indentUnit)
		patchValue = map[string]ManagedDERPRegion{
			idStr: region,
		}
	default:
		regionsObj, ok := regionsMember.Value.Value.(*hujson.Object)
		if !ok {
			return nil, fmt.Errorf("policy %q.%q must be a HuJSON object", derpMapKey, regionsKey)
		}
		targetContainerPath = "/" + derpMapKey + "/" + regionsKey
		patchPath = targetContainerPath + "/" + idStr
		valueBaseIndent = detectMemberIndent(regionsObj, rootMemberIndent+indentUnit+indentUnit)
		patchValue = region
		if _, existing := findObjectMember(regionsObj, idStr); existing != nil {
			op = "replace"
		} else {
			op = "add"
		}
	}

	rawValBytes, err := json.MarshalIndent(patchValue, valueBaseIndent, indentUnit)
	if err != nil {
		return nil, fmt.Errorf("marshal managed DERP region patch value: %w", err)
	}
	patchJSON, err := buildRFC6902Patch(op, patchPath, rawValBytes)
	if err != nil {
		return nil, err
	}

	patched, err := hujson.Parse(bytes.Clone(rawHuJSON))
	if err != nil {
		return nil, fmt.Errorf("re-parse HuJSON policy for patch: %w", err)
	}
	if err := patched.Patch(patchJSON); err != nil {
		return nil, fmt.Errorf("apply HuJSON RFC 6902 patch: %w", err)
	}

	tidyInsertedMember(&patched, targetContainerPath, patchPath, valueBaseIndent, indentUnit)

	out := patched.Pack()
	if err := VerifyUnmanagedPreserved(rawHuJSON, out, region.RegionID); err != nil {
		return nil, fmt.Errorf("post-patch safety guard aborted update: %w", err)
	}
	return out, nil
}

// RemoveManagedDERPRegion removes regionID from derpMap.regions in rawHuJSON using
// hujson.Value.Patch and verifies that all unmanaged policy content and comments remain untouched.
func RemoveManagedDERPRegion(rawHuJSON []byte, regionID int) ([]byte, error) {
	if err := ValidateRegionID(regionID); err != nil {
		return nil, err
	}

	doc, err := hujson.Parse(rawHuJSON)
	if err != nil {
		return nil, fmt.Errorf("parse HuJSON policy: %w", err)
	}
	rootObj, ok := doc.Value.(*hujson.Object)
	if !ok {
		return nil, errors.New("policy document root must be a HuJSON object")
	}

	derpMapKey, derpMapMember := findObjectMember(rootObj, "derpMap")
	if derpMapMember == nil {
		return nil, fmt.Errorf("%w: region %d (missing derpMap)", ErrRegionNotFound, regionID)
	}
	derpMapObj, ok := derpMapMember.Value.Value.(*hujson.Object)
	if !ok {
		return nil, fmt.Errorf("policy %q must be a HuJSON object", derpMapKey)
	}

	regionsKey, regionsMember := findObjectMember(derpMapObj, "regions")
	if regionsMember == nil {
		return nil, fmt.Errorf("%w: region %d (missing %s.regions)", ErrRegionNotFound, regionID, derpMapKey)
	}
	regionsObj, ok := regionsMember.Value.Value.(*hujson.Object)
	if !ok {
		return nil, fmt.Errorf("policy %q.%q must be a HuJSON object", derpMapKey, regionsKey)
	}

	idStr := strconv.Itoa(regionID)
	if _, existing := findObjectMember(regionsObj, idStr); existing == nil {
		return nil, fmt.Errorf("%w: region %d", ErrRegionNotFound, regionID)
	}

	patchPath := "/" + derpMapKey + "/" + regionsKey + "/" + idStr
	patchJSON, err := buildRFC6902Patch("remove", patchPath, nil)
	if err != nil {
		return nil, err
	}

	patched, err := hujson.Parse(bytes.Clone(rawHuJSON))
	if err != nil {
		return nil, fmt.Errorf("re-parse HuJSON policy for remove: %w", err)
	}
	if err := patched.Patch(patchJSON); err != nil {
		return nil, fmt.Errorf("apply HuJSON remove patch: %w", err)
	}

	out := patched.Pack()
	if err := VerifyUnmanagedPreserved(rawHuJSON, out, regionID); err != nil {
		return nil, fmt.Errorf("post-remove safety guard aborted update: %w", err)
	}
	return out, nil
}

// VerifyUnmanagedPreserved guarantees that changing managedRegionID left all other
// policy sections (acls, grants, groups, tagOwners, nodeAttrs, tests, omitDefaultRegions,
// unmanaged regions) and all comments outside the managed region entry completely intact.
func VerifyUnmanagedPreserved(before, after []byte, managedRegionID int) error {
	if err := ValidateRegionID(managedRegionID); err != nil {
		return err
	}

	beforeStd, err := hujson.Standardize(bytes.Clone(before))
	if err != nil {
		return fmt.Errorf("standardize before policy: %w", err)
	}
	afterStd, err := hujson.Standardize(bytes.Clone(after))
	if err != nil {
		return fmt.Errorf("standardize after policy: %w", err)
	}

	beforeMap, err := decodeGenericJSONObject(beforeStd)
	if err != nil {
		return fmt.Errorf("decode before policy JSON: %w", err)
	}
	afterMap, err := decodeGenericJSONObject(afterStd)
	if err != nil {
		return fmt.Errorf("decode after policy JSON: %w", err)
	}

	idStr := strconv.Itoa(managedRegionID)
	stripManagedRegionFromMap(beforeMap, afterMap, idStr)

	if !reflect.DeepEqual(beforeMap, afterMap) {
		return fmt.Errorf("%w: semantic diff detected outside derpMap.regions.%s", ErrUnmanagedPolicyModified, idStr)
	}

	beforeDoc, err := hujson.Parse(before)
	if err != nil {
		return fmt.Errorf("parse before HuJSON AST: %w", err)
	}
	afterDoc, err := hujson.Parse(after)
	if err != nil {
		return fmt.Errorf("parse after HuJSON AST: %w", err)
	}

	inBefore := hasManagedRegionInAST(beforeDoc, idStr)
	inAfter := hasManagedRegionInAST(afterDoc, idStr)

	beforeComments := collectUnmanagedComments(beforeDoc, idStr, inAfter)
	afterComments := collectUnmanagedComments(afterDoc, idStr, inBefore || inAfter)
	if !slices.Equal(beforeComments, afterComments) {
		return fmt.Errorf("%w: comments outside derpMap.regions.%s changed (before=%d, after=%d)",
			ErrUnmanagedPolicyModified, idStr, len(beforeComments), len(afterComments))
	}
	return nil
}

// ExportDERPPatch builds a read-only GitOps / AwaitingManualPublish export containing
// the isolated HuJSON snippet for regionID, a summary header, and a unified diff
// without performing any control-plane write calls.
func ExportDERPPatch(before, after []byte, regionID int) (string, error) {
	if err := VerifyUnmanagedPreserved(before, after, regionID); err != nil {
		return "", fmt.Errorf("cannot export unsafe patch: %w", err)
	}

	afterDoc, err := hujson.Parse(after)
	if err != nil {
		return "", fmt.Errorf("parse after policy: %w", err)
	}
	beforeDoc, err := hujson.Parse(before)
	if err != nil {
		return "", fmt.Errorf("parse before policy: %w", err)
	}

	idStr := strconv.Itoa(regionID)
	beforeMember := findRegionMemberInAST(beforeDoc, idStr)
	afterMember := findRegionMemberInAST(afterDoc, idStr)

	var action string
	var snippet string
	switch {
	case beforeMember == nil && afterMember != nil:
		action = "ADD"
	case beforeMember != nil && afterMember != nil:
		action = "UPDATE"
	case beforeMember != nil && afterMember == nil:
		action = "REMOVE"
	default:
		action = "NOOP"
	}

	if afterMember != nil {
		var region ManagedDERPRegion
		stdBytes, stdErr := hujson.Standardize(afterMember.Value.Pack())
		if stdErr == nil {
			if unmErr := json.Unmarshal(stdBytes, &region); unmErr == nil {
				prettyRegion, mErr := json.MarshalIndent(map[string]any{
					"derpMap": map[string]any{
						"regions": map[string]ManagedDERPRegion{
							idStr: region,
						},
					},
				}, "", "  ")
				if mErr == nil {
					snippet = string(prettyRegion)
				}
			}
		}
		if snippet == "" {
			snippet = fmt.Sprintf("\"derpMap\": {\n  \"regions\": {\n    %q: %s\n  }\n}", idStr, strings.TrimSpace(string(afterMember.Value.Pack())))
		}
	} else {
		snippet = fmt.Sprintf("// Remove region %q from derpMap.regions (leave all unmanaged regions and omitDefaultRegions untouched)", idStr)
	}

	diff := unifiedLineDiff("policy.before.hujson", "policy.after.hujson", string(before), string(after))

	var sb strings.Builder
	sb.WriteString("# Observer Read-Only DERP Policy Patch Export (AwaitingManualPublish / GitOps)\n")
	sb.WriteString(fmt.Sprintf("# RegionID: %d | Action: %s | Mode: READ_ONLY_EXPORT (no control-plane write executed)\n\n", regionID, action))
	sb.WriteString("## HuJSON Region Snippet\n")
	sb.WriteString(snippet)
	sb.WriteString("\n\n## Unified Diff\n")
	sb.WriteString(diff)
	if !strings.HasSuffix(diff, "\n") {
		sb.WriteString("\n")
	}
	return sb.String(), nil
}

func buildRFC6902Patch(op, path string, rawValue []byte) ([]byte, error) {
	opJSON, err := json.Marshal(op)
	if err != nil {
		return nil, fmt.Errorf("marshal patch op: %w", err)
	}
	pathJSON, err := json.Marshal(path)
	if err != nil {
		return nil, fmt.Errorf("marshal patch path: %w", err)
	}
	if op == "remove" {
		return []byte(fmt.Sprintf(`[{"op":%s,"path":%s}]`, opJSON, pathJSON)), nil
	}
	return []byte(fmt.Sprintf(`[{"op":%s,"path":%s,"value":%s}]`, opJSON, pathJSON, rawValue)), nil
}

func tidyInsertedMember(doc *hujson.Value, containerPath, memberPath, memberIndent, indentUnit string) {
	var container *hujson.Object
	if containerPath == "" {
		if obj, ok := doc.Value.(*hujson.Object); ok {
			container = obj
		}
	} else if cv := doc.Find(containerPath); cv != nil {
		if obj, ok := cv.Value.(*hujson.Object); ok {
			container = obj
		}
	}
	if container == nil || len(container.Members) == 0 {
		return
	}

	lastSlash := strings.LastIndexByte(memberPath, '/')
	if lastSlash < 0 {
		return
	}
	memberKey := memberPath[lastSlash+1:]
	idx := -1
	for i := range container.Members {
		if lit, ok := container.Members[i].Name.Value.(hujson.Literal); ok && lit.String() == memberKey {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}

	m := &container.Members[idx]
	// Ensure clean newline + indentation before newly inserted key without altering
	// any preceding member's trailing comments.
	if !bytes.HasSuffix(m.Name.BeforeExtra, []byte("\n"+memberIndent)) {
		if idx == 0 && len(container.Members) == 1 {
			m.Name.BeforeExtra = []byte("\n" + memberIndent)
		} else if !bytes.Contains(m.Name.BeforeExtra, []byte{'\n'}) {
			m.Name.BeforeExtra = append(bytes.TrimRight(m.Name.BeforeExtra, " \t"), []byte("\n"+memberIndent)...)
		} else {
			lastNL := bytes.LastIndexByte(m.Name.BeforeExtra, '\n')
			if len(bytes.TrimSpace(m.Name.BeforeExtra[lastNL+1:])) == 0 {
				m.Name.BeforeExtra = append(m.Name.BeforeExtra[:lastNL+1], []byte(memberIndent)...)
			} else {
				m.Name.BeforeExtra = append(m.Name.BeforeExtra, []byte("\n"+memberIndent)...)
			}
		}
	}

	// Ensure space after colon (`"901": {`)
	if len(m.Value.BeforeExtra) == 0 {
		m.Value.BeforeExtra = []byte(" ")
	}

	// Preserve trailing comma style of sibling members if present.
	trailingCommaStyle := false
	for i := range container.Members {
		if i != idx && container.Members[i].Value.AfterExtra != nil {
			trailingCommaStyle = true
			break
		}
	}
	if trailingCommaStyle && idx == len(container.Members)-1 && m.Value.AfterExtra == nil {
		m.Value.AfterExtra = []byte{}
	}

	// Ensure closing brace of newly created empty containers sits on its own line.
	if !bytes.Contains(container.AfterExtra, []byte{'\n'}) {
		parentIndent := strings.TrimSuffix(memberIndent, indentUnit)
		container.AfterExtra = append(bytes.TrimRight(container.AfterExtra, " \t"), []byte("\n"+parentIndent)...)
	}
}

func findObjectMember(obj *hujson.Object, target string) (string, *hujson.ObjectMember) {
	if obj == nil {
		return "", nil
	}
	for i := range obj.Members {
		lit, ok := obj.Members[i].Name.Value.(hujson.Literal)
		if ok && lit.String() == target {
			return lit.String(), &obj.Members[i]
		}
	}
	for i := range obj.Members {
		lit, ok := obj.Members[i].Name.Value.(hujson.Literal)
		if ok && strings.EqualFold(lit.String(), target) {
			return lit.String(), &obj.Members[i]
		}
	}
	return "", nil
}

func detectIndentUnit(obj *hujson.Object) string {
	for i := range obj.Members {
		indent := trailingLineIndent(obj.Members[i].Name.BeforeExtra)
		if indent != "" {
			if strings.HasPrefix(indent, "\t") {
				return "\t"
			}
			return indent
		}
	}
	return "  "
}

func detectMemberIndent(obj *hujson.Object, fallback string) string {
	for i := range obj.Members {
		indent := trailingLineIndent(obj.Members[i].Name.BeforeExtra)
		if indent != "" {
			return indent
		}
	}
	return fallback
}

func trailingLineIndent(extra hujson.Extra) string {
	lastNL := bytes.LastIndexByte(extra, '\n')
	if lastNL < 0 {
		return ""
	}
	tail := extra[lastNL+1:]
	for _, b := range tail {
		if b != ' ' && b != '\t' {
			return ""
		}
	}
	return string(tail)
}

func decodeGenericJSONObject(std []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(std))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("policy root must be a JSON object")
	}
	return m, nil
}

func findMapKeyFold(m map[string]any, target string) (string, any, bool) {
	if v, ok := m[target]; ok {
		return target, v, true
	}
	for k, v := range m {
		if strings.EqualFold(k, target) {
			return k, v, true
		}
	}
	return "", nil, false
}

func stripManagedRegionFromMap(beforeMap, afterMap map[string]any, idStr string) {
	dmKeyBefore, dmValBefore, hadDM := findMapKeyFold(beforeMap, "derpMap")
	dmKeyAfter, dmValAfter, hasDMAfter := findMapKeyFold(afterMap, "derpMap")

	var hadRegionsBefore bool
	if hadDM {
		if dmBefore, ok := dmValBefore.(map[string]any); ok {
			if regKeyBefore, regValBefore, okReg := findMapKeyFold(dmBefore, "regions"); okReg {
				hadRegionsBefore = true
				if regBefore, okMap := regValBefore.(map[string]any); okMap {
					delete(regBefore, idStr)
				}
				_ = regKeyBefore
			}
		}
		_ = dmKeyBefore
	}

	if hasDMAfter {
		if dmAfter, ok := dmValAfter.(map[string]any); ok {
			if regKeyAfter, regValAfter, okReg := findMapKeyFold(dmAfter, "regions"); okReg {
				if regAfter, okMap := regValAfter.(map[string]any); okMap {
					delete(regAfter, idStr)
					if !hadRegionsBefore && len(regAfter) == 0 {
						delete(dmAfter, regKeyAfter)
					}
				}
			}
			if !hadDM && len(dmAfter) == 0 {
				delete(afterMap, dmKeyAfter)
			}
		}
	}
}

func findRegionsObjectInAST(doc hujson.Value) *hujson.Object {
	rootObj, ok := doc.Value.(*hujson.Object)
	if !ok {
		return nil
	}
	_, dmMember := findObjectMember(rootObj, "derpMap")
	if dmMember == nil {
		return nil
	}
	dmObj, ok := dmMember.Value.Value.(*hujson.Object)
	if !ok {
		return nil
	}
	_, regMember := findObjectMember(dmObj, "regions")
	if regMember == nil {
		return nil
	}
	regObj, ok := regMember.Value.Value.(*hujson.Object)
	if !ok {
		return nil
	}
	return regObj
}

func findRegionMemberInAST(doc hujson.Value, idStr string) *hujson.ObjectMember {
	regObj := findRegionsObjectInAST(doc)
	if regObj == nil {
		return nil
	}
	_, m := findObjectMember(regObj, idStr)
	return m
}

func hasManagedRegionInAST(doc hujson.Value, idStr string) bool {
	return findRegionMemberInAST(doc, idStr) != nil
}

func collectUnmanagedComments(doc hujson.Value, managedID string, keepManagedMemberBoundary bool) []string {
	regionsObj := findRegionsObjectInAST(doc)
	var out []string
	var walk func(v hujson.Value)
	walk = func(v hujson.Value) {
		out = appendCommentsFromExtra(out, v.BeforeExtra)
		switch val := v.Value.(type) {
		case *hujson.Object:
			if val == regionsObj {
				skipNextPrefix := 0
				for i := range val.Members {
					m := &val.Members[i]
					lit, ok := m.Name.Value.(hujson.Literal)
					if ok && lit.String() == managedID {
						beforeSlice := m.Name.BeforeExtra
						if skipNextPrefix > 0 && skipNextPrefix <= len(beforeSlice) {
							beforeSlice = beforeSlice[skipNextPrefix:]
						}
						skipNextPrefix = 0

						prevEnd, currStart := classifyExtraComments(beforeSlice)
						if keepManagedMemberBoundary {
							out = appendCommentsFromExtra(out, beforeSlice)
						} else {
							_ = prevEnd
							out = appendCommentsFromExtra(out, beforeSlice[:currStart])
							// Exclude first-line trailing comment of the removed managed entry from the next extra.
							var nextExtra hujson.Extra
							if i+1 < len(val.Members) {
								nextExtra = val.Members[i+1].Name.BeforeExtra
							} else {
								nextExtra = val.AfterExtra
							}
							nextPrevEnd, _ := classifyExtraComments(nextExtra)
							skipNextPrefix = nextPrevEnd
						}
						// Intentionally skip m.Name.AfterExtra, m.Value, and m.Value extras.
						continue
					}

					beforeSlice := m.Name.BeforeExtra
					if skipNextPrefix > 0 && skipNextPrefix <= len(beforeSlice) {
						beforeSlice = beforeSlice[skipNextPrefix:]
					}
					skipNextPrefix = 0

					out = appendCommentsFromExtra(out, beforeSlice)
					out = appendCommentsFromExtra(out, m.Name.AfterExtra)
					walk(m.Value)
				}
				afterSlice := val.AfterExtra
				if skipNextPrefix > 0 && skipNextPrefix <= len(afterSlice) {
					afterSlice = afterSlice[skipNextPrefix:]
				}
				out = appendCommentsFromExtra(out, afterSlice)
			} else {
				for i := range val.Members {
					walk(val.Members[i].Name)
					walk(val.Members[i].Value)
				}
				out = appendCommentsFromExtra(out, val.AfterExtra)
			}
		case *hujson.Array:
			for i := range val.Elements {
				walk(val.Elements[i])
			}
			out = appendCommentsFromExtra(out, val.AfterExtra)
		}
		out = appendCommentsFromExtra(out, v.AfterExtra)
	}
	walk(doc)
	return out
}

func appendCommentsFromExtra(dst []string, extra hujson.Extra) []string {
	b := []byte(extra)
	for len(b) > 0 {
		nw := consumeExtraWhitespace(b)
		b = b[nw:]
		if len(b) == 0 {
			break
		}
		nc := consumeExtraComment(b)
		if nc <= 0 {
			break
		}
		comment := strings.TrimRight(string(b[:nc]), " \t\r\n")
		if comment != "" {
			dst = append(dst, comment)
		}
		b = b[nc:]
	}
	return dst
}

// classifyExtraComments mirrors hujson's internal comment ownership heuristic so
// trailing comments belonging to a previous unmanaged member are preserved when the
// subsequent managed member is removed.
func classifyExtraComments(b hujson.Extra) (prevEnd, currStart int) {
	var firstDivider, lastDivider, numDividers int
	var n, prevNewline int
	for len(b) > n {
		nw := consumeExtraWhitespace(b[n:])
		if prevNewline+bytes.Count(b[n:][:nw], []byte("\n")) >= 2 {
			if numDividers == 0 {
				firstDivider = n
			}
			lastDivider = n
			numDividers++
		}
		n += nw

		nc := consumeExtraComment(b[n:])
		if nc <= 0 {
			break
		}
		prevNewline = 0
		if bytes.HasSuffix(b[n:][:nc], []byte("\n")) {
			prevNewline = 1
		}
		n += nc
	}
	if numDividers == 0 {
		nw := consumeExtraWhitespace(b)
		nc := consumeExtraComment(b[nw:])
		if n = nw + nc; bytes.Count(b[:n], []byte("\n")) == 1 && bytes.HasSuffix(b[:n], []byte("\n")) {
			return n, n
		}
		return 0, 0
	}
	return firstDivider, lastDivider
}

func consumeExtraWhitespace(b []byte) int {
	n := 0
	for n < len(b) && (b[n] == ' ' || b[n] == '\t' || b[n] == '\r' || b[n] == '\n') {
		n++
	}
	return n
}

func consumeExtraComment(b []byte) int {
	switch {
	case bytes.HasPrefix(b, []byte("//")):
		i := bytes.IndexByte(b[2:], '\n')
		if i < 0 {
			return len(b)
		}
		return 2 + i + 1
	case bytes.HasPrefix(b, []byte("/*")):
		i := bytes.Index(b[2:], []byte("*/"))
		if i < 0 {
			return -1
		}
		return 2 + i + 2
	default:
		return 0
	}
}

func unifiedLineDiff(fromName, toName, beforeText, afterText string) string {
	a := splitLinesPreserveContent(beforeText)
	b := splitLinesPreserveContent(afterText)

	// Compute LCS table for deterministic minimal line diff.
	m, n := len(a), len(b)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	type diffLine struct {
		op   byte // ' ', '-', '+'
		text string
	}
	var edits []diffLine
	i, j := 0, 0
	for i < m && j < n {
		if a[i] == b[j] {
			edits = append(edits, diffLine{' ', a[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			edits = append(edits, diffLine{'-', a[i]})
			i++
		} else {
			edits = append(edits, diffLine{'+', b[j]})
			j++
		}
	}
	for i < m {
		edits = append(edits, diffLine{'-', a[i]})
		i++
	}
	for j < n {
		edits = append(edits, diffLine{'+', b[j]})
		j++
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("--- %s\n+++ %s\n", fromName, toName))

	const contextLines = 3
	hasChange := false
	for idx := 0; idx < len(edits); {
		if edits[idx].op == ' ' {
			idx++
			continue
		}
		hasChange = true
		start := idx - contextLines
		if start < 0 {
			start = 0
		}
		end := idx
		for end < len(edits) {
			if edits[end].op != ' ' {
				end++
				continue
			}
			// Include trailing context up to 2*contextLines gap to merge nearby hunks.
			nextChange := end
			for nextChange < len(edits) && edits[nextChange].op == ' ' && nextChange-end <= contextLines*2 {
				nextChange++
			}
			if nextChange < len(edits) && edits[nextChange].op != ' ' {
				end = nextChange
				continue
			}
			break
		}
		hunkEnd := end + contextLines
		if hunkEnd > len(edits) {
			hunkEnd = len(edits)
		}

		oldStart, newStart := 1, 1
		for k := 0; k < start; k++ {
			if edits[k].op != '+' {
				oldStart++
			}
			if edits[k].op != '-' {
				newStart++
			}
		}
		oldCount, newCount := 0, 0
		for k := start; k < hunkEnd; k++ {
			if edits[k].op != '+' {
				oldCount++
			}
			if edits[k].op != '-' {
				newCount++
			}
		}
		sb.WriteString(fmt.Sprintf("@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount))
		for k := start; k < hunkEnd; k++ {
			sb.WriteByte(edits[k].op)
			sb.WriteString(edits[k].text)
			sb.WriteByte('\n')
		}
		idx = hunkEnd
	}
	if !hasChange {
		sb.WriteString("@@ -0,0 +0,0 @@\n (no policy changes)\n")
	}
	return sb.String()
}

func splitLinesPreserveContent(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}
