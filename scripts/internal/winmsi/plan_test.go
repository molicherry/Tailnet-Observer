package winmsi

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func testPlan(t *testing.T) map[string]table {
	t.Helper()
	files := make([]file, len(payload))
	for i, name := range payload {
		files[i] = file{ID: fmt.Sprintf("F%03d", i+1), Name: name, Size: int64(i + 1)}
	}
	plan := map[string]table{}
	for _, tab := range tables(files) {
		if _, ok := plan[tab.Name]; ok {
			t.Fatalf("duplicate table %s", tab.Name)
		}
		plan[tab.Name] = tab
		raw, err := tab.text()
		if err != nil || strings.Count(string(raw), "\r\n") != len(tab.Rows)+3 {
			t.Fatalf("invalid %s: %v", tab.Name, err)
		}
		cols, types := strings.Fields(tab.Columns), strings.Fields(tab.Types)
		indices := map[string]int{}
		for i, c := range cols {
			indices[c] = i
		}
		seen := map[string]bool{}
		for _, r := range tab.Rows {
			key := ""
			for _, k := range strings.Fields(tab.Keys) {
				idx, ok := indices[k]
				if !ok {
					t.Fatalf("unknown key %s.%s", tab.Name, k)
				}
				key += "\t" + r[idx]
			}
			if seen[key] {
				t.Fatalf("duplicate key in %s", tab.Name)
			}
			seen[key] = true
			for i, v := range r {
				ty := types[i]
				if v == "" {
					if ty[0] >= 'a' {
						t.Fatalf("missing %s.%s", tab.Name, cols[i])
					}
					continue
				}
				n, err := strconv.Atoi(ty[1:])
				if err != nil {
					t.Fatal(err)
				}
				switch strings.ToLower(ty[:1]) {
				case "i":
					if _, err := strconv.ParseInt(v, 10, 8*n); err != nil {
						t.Errorf("invalid integer %s.%s", tab.Name, cols[i])
					}
				case "l", "s":
					if n != 0 && len(v) > n {
						t.Errorf("%s.%s is %d bytes, limit %d", tab.Name, cols[i], len(v), n)
					}
				default:
					t.Fatalf("unsupported IDT type %s", ty)
				}
			}
		}
	}
	return plan
}

func TestIsolatedInstallation(t *testing.T) {
	plan := testPlan(t)
	sig, present := plan["Signature"]
	if !present || sig.Keys != "Signature" || len(sig.Rows) != 0 ||
		sig.Columns != "Signature FileName MinVersion MaxVersion MinSize MaxSize MinDate MaxDate Languages" {
		t.Fatal("raw registry and directory searches require the empty MSI Signature table")
	}
	if len(plan["LaunchCondition"].Rows) != 3 || !strings.Contains(plan["LaunchCondition"].Rows[0][0], platform) {
		t.Fatal("missing Windows x64 platform check")
	}
	for _, want := range []string{`MsiNTProductType = 1`, `MsiNTProductType = 3`, `WININSTALL = "Server"`, `WINBUILD = "20348"`, `WINBUILD = "26100"`} {
		if !strings.Contains(platform, want) {
			t.Errorf("missing platform test %q", want)
		}
	}
	for prop, name := range map[string]string{"WINBUILD": "CurrentBuildNumber", "WININSTALL": "InstallationType"} {
		found := false
		for _, search := range plan["AppSearch"].Rows {
			if search[0] != prop {
				continue
			}
			for _, loc := range plan["RegLocator"].Rows {
				if loc[0] == search[1] && loc[1] == "2" && loc[2] == `SOFTWARE\Microsoft\Windows NT\CurrentVersion` && loc[3] == name && loc[4] == "18" {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("missing native Windows registry search for %s", prop)
		}
	}
	gate := plan["LaunchCondition"].Rows[1][0] + " " + plan["LaunchCondition"].Rows[2][0]
	for _, s := range []string{"NOT Installed AND NOT SERVICEIMAGE AND NOT SERVICETYPE AND NOT CLIENTSTATE AND NOT KITROOT AND NOT ORIGINALDIR", "Installed AND ((NOT SERVICEIMAGE AND NOT SERVICETYPE) OR SERVICEIMAGE ~= ExpectedService", "SERVICEIMAGE ~= ExpectedExpandable", "SERVICEIMAGE ~= ExpectedUnquoted", "SERVICEIMAGE ~= ExpectedRaw"} {
		if !strings.Contains(gate, s) {
			t.Fatalf("missing service/state guard %q", s)
		}
	}
	for _, r := range plan["AppSearch"].Rows {
		if strings.ToUpper(r[0]) != r[0] || !strings.Contains(" "+supplied+" ", " "+r[0]+" ") {
			t.Fatalf("invalid search property %s", r[0])
		}
	}
	seq := map[string]int{}
	cond := map[string]string{}
	for _, r := range plan["InstallExecuteSequence"].Rows {
		seq[r[0]], _ = strconv.Atoi(r[2])
		cond[r[0]] = r[1]
		if strings.Contains(r[1], "OBSERVERDESKTOP") && r[0] != "CreateShortcuts" {
			t.Fatal("desktop option changed service or guard behavior", r[0])
		}
	}
	if cond["CreateShortcuts"] != `NOT (OBSERVERDESKTOP = "1")` || cond["RemoveShortcuts"] != "" {
		t.Fatal("standalone and unified desktop links must not collide")
	}
	prev := 0
	for _, k := range []string{"CostFinalize", "GuardInputs", "AppSearch", "Quoted", "Expanded", "Unquoted", "Raw", "LaunchConditions", "InstallValidate", "GuardMaintenance", "InstallInitialize", "StopServices", "DeleteServices", "RemoveFiles", "InstallFiles", "InstallServices", "StartServices", "InstallFinalize"} {
		if seq[k] <= prev {
			t.Fatalf("invalid execution order near %s", k)
		}
		prev = seq[k]
	}
	if cond["GuardInputs"] != supplied || cond["GuardMaintenance"] != "Installed AND NOT (REMOVE~=\"ALL\")" {
		t.Fatal("missing synthetic input or maintenance check")
	}
	for _, act := range plan["CustomAction"].Rows {
		if (act[0] == "GuardInputs" || act[0] == "GuardMaintenance") && act[1] == "19" && act[2] == "" && act[3] != "" {
			continue
		}
		if act[1] != "51" || !strings.HasPrefix(act[2], "Expected") || !strings.Contains(act[3], "[InstallDir]tailscaled.exe") || seq[act[0]] >= seq["LaunchConditions"] {
			t.Fatal("unexpected custom action")
		}
	}
	for _, k := range []string{"StopServices", "DeleteServices"} {
		if cond[k] != "REMOVE~=\"ALL\"" {
			t.Fatalf("unexpected service removal %s", k)
		}
	}
	for _, k := range []string{"InstallServices", "StartServices"} {
		if cond[k] != "NOT Installed" {
			t.Fatalf("unexpected service maintenance %s", k)
		}
	}
	svc, ctrl := plan["ServiceInstall"].Rows, plan["ServiceControl"].Rows
	if len(svc) != 1 || len(ctrl) != 1 || svc[0][1] != "Tailscale" || svc[0][1] != ctrl[0][1] || svc[0][3] != "16" || svc[0][4] != "2" || svc[0][5] != "32769" || ctrl[0][2] != "161" || svc[0][11] != ctrl[0][5] || svc[0][11] != plan["File"].Rows[0][1] || payload[0] != "tailscaled.exe" {
		t.Fatal("unexpected service registration")
	}
}

func TestCabinetContract(t *testing.T) {
	plan := testPlan(t)
	pattern := regexp.MustCompile("^[{][0-9A-F]{8}-[0-9A-F]{4}-4[0-9A-F]{3}-[89AB][0-9A-F]{3}-[0-9A-F]{12}[}]$")
	seen := map[string]bool{}
	if !pattern.MatchString(packageCode()) || packageCode() == packageCode() {
		t.Fatal("invalid package identity")
	}
	if len(plan["File"].Rows) != 15 || plan["Media"].Rows[0][3] != "#payload.cab" || plan["Media"].Rows[0][1] != "15" {
		t.Fatal("missing package content")
	}
	for i, name := range payload {
		f, c := plan["File"].Rows[i], plan["Component"].Rows[i]
		if !pattern.MatchString(c[1]) || seen[c[1]] || c[1] != componentID(name) || c[3] != "256" || c[0] != f[1] || c[5] != f[0] || f[7] != strconv.Itoa(i+1) || !strings.HasSuffix(f[2], "|"+name) || plan["FeatureComponents"].Rows[i][1] != c[0] {
			t.Fatalf("invalid component %s", name)
		}
		seen[c[1]] = true
	}
	for _, bad := range []table{{}, {Name: "X", Columns: "A", Types: "s72", Keys: "A", Rows: [][]string{{"x\ty"}}}, {Name: "X", Columns: "A", Types: "s72", Keys: "A", Rows: [][]string{{"x", "y"}}}} {
		if _, err := bad.text(); err == nil {
			t.Fatal("accepted malformed installer table")
		}
	}
}
