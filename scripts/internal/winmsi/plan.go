// Package winmsi describes an isolated, clean-host Windows developer MSI.
// Building the installer and reading it back do not start an install session.
// An opt-in Windows test checks AppSearch with a restricted MSI handle.
package winmsi

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

const (
	installerVersion = "0.0.1"
	kitVersion       = release.WindowsDevelopment
	fileName         = "Observer-Setup-x64.msi"
	cabinet          = "payload.cab"
	productCode      = "{D40C3E98-A7C4-4E7B-9C48-61AAAE2112D8}"
	upgradeCode      = "{ED5D9220-E0D9-43CF-97C6-229F9C8086CE}"
)

type file struct {
	ID, Name string
	Size     int64
	Sum      [32]byte
}

// Use stable keys, not physical paths or user-controlled command arguments.
// The core service binary is the key path of the service component.
var payload = []string{
	"tailscaled.exe", "tailscale.exe", "observer-agent-full.exe", "Observer-Desktop.exe", "observer-doctor.exe",
	"wintun.dll", "Wintun-LICENSE.txt", "BUILD.txt", "Desktop-Notices.txt", "Go-LICENSE.txt",
	"Tailscale-LICENSE.txt", "Tailscale-Notices.md", "Tailscale-PATENTS.txt", "Tailscale-Windows.md", "Wails-LICENSE.txt",
}

func proofSuffix(files []file) string {
	var proof strings.Builder
	proof.WriteString("Embedded cabinet, read back from final MSI and checked file by file:\n")
	for _, f := range files {
		fmt.Fprintf(&proof, "%x  %s\n", f.Sum, f.Name)
	}
	return proof.String()
}

func guid(v []byte) string {
	v[6] = v[6]&15 | 64
	v[8] = v[8]&63 | 128
	return fmt.Sprintf("{%X-%X-%X-%X-%X}", v[:4], v[4:6], v[6:8], v[8:10], v[10:16])
}
func packageCode() string {
	var id [16]byte
	rand.Read(id[:])
	return guid(id[:])
}
func componentID(name string) string {
	digest := sha256.Sum256([]byte("Observer Full x64 development component v1/" + name))
	return guid(digest[:16])
}

// An IDT file consists of a tab-separated header, column types,
// table name and primary keys, then the literal data rows.
type table struct {
	Name, Columns, Types, Keys string
	Rows                       [][]string
}

func (t table) text() ([]byte, error) {
	var b bytes.Buffer
	n := len(strings.Fields(t.Columns))
	if n < 1 || len(strings.Fields(t.Types)) != n || t.Keys == "" {
		return nil, errors.New("invalid table header")
	}
	for _, s := range []string{t.Columns, t.Types, t.Name + " " + t.Keys} {
		b.WriteString(strings.Join(strings.Fields(s), "\t") + "\r\n")
	}
	for _, r := range t.Rows {
		if len(r) != n {
			return nil, fmt.Errorf("bad %s row size", t.Name)
		}
		for _, v := range r {
			if strings.IndexFunc(v, func(c rune) bool { return c < 32 || c > 126 }) >= 0 {
				return nil, errors.New("non-ASCII installer value")
			}
		}
		b.WriteString(strings.Join(r, "\t") + "\r\n")
	}
	return b.Bytes(), nil
}

// AppSearch requires public uppercase properties. Reject supplied results
// before searching. Resolve installation directories before the guard runs.
// The expected paths are private properties, set by type 51 actions only.
const supplied = "SERVICEIMAGE OR SERVICETYPE OR CLIENTSTATE OR NATIVEARCH OR WINMAJOR OR WINBUILD OR WININSTALL OR KITROOT OR ORIGINALDIR"
const cleanHost = "NOT Installed AND NOT SERVICEIMAGE AND NOT SERVICETYPE AND NOT CLIENTSTATE AND NOT KITROOT AND NOT ORIGINALDIR"

// Only the standalone MSI publishes its own menu item. The universal
// installer publishes the same companion shortcut on both supported paths.
// This public property never participates in service or identity decisions.
const standaloneLink = `NOT (OBSERVERDESKTOP = "1")`
const ownedService = "Installed AND ((NOT SERVICEIMAGE AND NOT SERVICETYPE) OR SERVICEIMAGE ~= ExpectedService OR SERVICEIMAGE ~= ExpectedExpandable OR SERVICEIMAGE ~= ExpectedUnquoted OR SERVICEIMAGE ~= ExpectedRaw)"

// Use CurrentBuildNumber from the native registry. The Installer's
// compatibility version cannot distinguish these two Server releases.
const platform = `VersionNT64 AND NATIVEARCH = "AMD64" AND WINMAJOR = "#10" AND (MsiNTProductType = 1 OR (MsiNTProductType = 3 AND WININSTALL = "Server" AND (WINBUILD = "20348" OR WINBUILD = "26100")))`

func tables(files []file) []table {
	rows := [][]string{}
	components := [][]string{}
	features := [][]string{}
	var daemon, desktop, link string
	for i, f := range files {
		component := "C" + f.ID
		rows = append(rows, []string{f.ID, component, fmt.Sprintf("OB%03d.BIN|%s", i+1, f.Name), fmt.Sprint(f.Size), "", "", "512", fmt.Sprint(i + 1)})
		components = append(components, []string{component, componentID(f.Name), "InstallDir", "256", "", f.ID})
		features = append(features, []string{"Full", component})
		if f.Name == "tailscaled.exe" {
			daemon = component
		}
		if f.Name == "Observer-Desktop.exe" {
			desktop = component
			link = "[#" + f.ID + "]"
		}
	}
	return []table{
		{"Property", "Property Value", "s72 l0", "Property", [][]string{
			{"ProductCode", productCode}, {"UpgradeCode", upgradeCode}, {"ProductLanguage", "1033"}, {"ProductVersion", installerVersion},
			{"ProductName", "Tailnet Observer Full (development)"}, {"Manufacturer", "Tailnet Observer"}, {"ALLUSERS", "1"}, {"ARPNOMODIFY", "1"}, {"ARPNOREPAIR", "1"},
		}},
		{"Directory", "Directory Directory_Parent DefaultDir", "s72 S72 l255", "Directory", [][]string{
			{"TARGETDIR", "", "SourceDir"}, {"ProgramFiles64Folder", "TARGETDIR", "."}, {"InstallDir", "ProgramFiles64Folder", "TOBSFULL|Tailnet Observer Full"},
			{"ProgramMenuFolder", "TARGETDIR", "."}, {"CommonAppDataFolder", "TARGETDIR", "."},
		}},
		{"Component", "Component ComponentId Directory_ Attributes Condition KeyPath", "s72 S38 s72 i2 S255 S72", "Component", components},
		{"Feature", "Feature Feature_Parent Title Description Display Level Directory_ Attributes", "s38 S38 L64 L255 I2 i2 S72 i2", "Feature", [][]string{
			{"Full", "", "Tailnet Observer Full", "Windows x64 development build", "1", "1", "InstallDir", "0"},
		}},
		{"FeatureComponents", "Feature_ Component_", "s38 s72", "Feature_ Component_", features},
		{"File", "File Component_ FileName FileSize Version Language Attributes Sequence", "s72 s72 l255 i4 S72 S20 I2 i2", "File", rows},
		{"Media", "DiskId LastSequence DiskPrompt Cabinet VolumeLabel Source", "i2 i4 L64 S255 S32 S72", "DiskId", [][]string{{"1", fmt.Sprint(len(files)), "", "#" + cabinet, "", ""}}},
		{"Shortcut", "Shortcut Directory_ Name Component_ Target Arguments Description Hotkey Icon_ IconIndex ShowCmd WkDir", "s72 s72 l128 s72 s72 S255 L255 I2 S72 I2 I2 S72", "Shortcut", [][]string{
			{"DesktopLink", "ProgramMenuFolder", "TOBSFULL|Observer Desktop", desktop, link, "", "Local status and driver checks", "", "", "", "1", "InstallDir"},
		}},
		{"ServiceInstall", "ServiceInstall Name DisplayName ServiceType StartType ErrorControl LoadOrderGroup Dependencies StartName Password Arguments Component_ Description",
			"s72 s255 L255 i4 i4 i4 S255 S255 S255 S255 S255 s72 L255", "ServiceInstall", [][]string{
				{"VPN", "Tailscale", "Tailnet Observer Full (development)", "16", "2", "32769", "", "", "", "", "", daemon, "Local Windows VPN core for Tailnet Observer."},
			}},
		{"ServiceControl", "ServiceControl Name Event Arguments Wait Component_", "s72 l255 i2 L255 I2 s72", "ServiceControl", [][]string{
			{"VPN", "Tailscale", "161", "", "1", daemon},
		}},
		// AppSearch queries Signature even for raw registry values and
		// directories. It needs the table, with no file signatures for
		// these locators. Omitting it causes MSI error 2228.
		{"Signature", "Signature FileName MinVersion MaxVersion MinSize MaxSize MinDate MaxDate Languages", "s72 s255 S20 S20 I4 I4 I4 I4 S255", "Signature", nil},
		{"RegLocator", "Signature_ Root Key Name Type", "s72 i2 s255 S255 I2", "Signature_", [][]string{
			{"ExistingPath", "2", `SYSTEM\CurrentControlSet\Services\Tailscale`, "ImagePath", "18"},
			{"ServiceType", "2", `SYSTEM\CurrentControlSet\Services\Tailscale`, "Type", "18"},
			{"Architecture", "2", `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`, "PROCESSOR_ARCHITECTURE", "18"},
			{"MajorVersion", "2", `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, "CurrentMajorVersionNumber", "18"},
			{"BuildNumber", "2", `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, "CurrentBuildNumber", "18"},
			{"InstallType", "2", `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, "InstallationType", "18"},
		}},
		{"DrLocator", "Signature_ Parent Path Depth", "s72 S72 L255 I2", "Signature_ Parent Path", [][]string{
			{"StateDirectory", "", "[CommonAppDataFolder]Tailscale", "0"},
			{"InstallDirectory", "", "[InstallDir]", "0"},
			{"OriginalDirectory", "", "[ProgramFiles64Folder]Tailscale", "0"},
		}},
		{"AppSearch", "Property Signature_", "s72 s72", "Property Signature_", [][]string{
			{"SERVICEIMAGE", "ExistingPath"}, {"SERVICETYPE", "ServiceType"}, {"NATIVEARCH", "Architecture"}, {"WINMAJOR", "MajorVersion"}, {"CLIENTSTATE", "StateDirectory"},
			{"WINBUILD", "BuildNumber"}, {"WININSTALL", "InstallType"},
			{"KITROOT", "InstallDirectory"}, {"ORIGINALDIR", "OriginalDirectory"},
		}},
		// Type 19 only stops execution with an error. Type 51 sets a property.
		{"CustomAction", "Action Type Source Target", "s72 i2 S72 S255", "Action", [][]string{
			{"GuardInputs", "19", "", "Existing installation checks cannot be supplied externally."},
			{"GuardMaintenance", "19", "", "Development kits support complete removal only. Repair and modification are unavailable."},
			{"Quoted", "51", "ExpectedService", `"[InstallDir]tailscaled.exe"`},
			{"Expanded", "51", "ExpectedExpandable", `#%"[InstallDir]tailscaled.exe"`},
			{"Unquoted", "51", "ExpectedUnquoted", "[InstallDir]tailscaled.exe"},
			{"Raw", "51", "ExpectedRaw", "#%[InstallDir]tailscaled.exe"},
		}},
		{"LaunchCondition", "Condition Description", "s255 l255", "Condition", [][]string{
			{"Installed OR (" + platform + ")", "Requires Windows 10/11 x64 or Windows Server 2022/2025 x64 with Desktop Experience (excluding domain controllers)."},
			{"Installed OR (" + cleanHost + ")", "This lab build requires an isolated machine with no previous service, state or installation directory."},
			{"NOT Installed OR (" + ownedService + ")", "Another client may own the service. Stop and inspect the machine."},
		}},
		{"InstallExecuteSequence", "Action Condition Sequence", "s72 S255 I2", "Action", [][]string{
			{"CostInitialize", "", "800"}, {"FileCost", "", "900"}, {"CostFinalize", "", "1000"},
			{"GuardInputs", supplied, "1005"}, {"AppSearch", "", "1010"}, {"Quoted", "", "1020"}, {"Expanded", "", "1030"}, {"Unquoted", "", "1040"}, {"Raw", "", "1050"},
			{"LaunchConditions", "", "1100"}, {"InstallValidate", "", "1400"}, {"GuardMaintenance", "Installed AND NOT (REMOVE~=\"ALL\")", "1450"}, {"InstallInitialize", "", "1500"},
			{"ProcessComponents", "", "1600"}, {"UnpublishFeatures", "", "1800"},
			{"StopServices", "REMOVE~=\"ALL\"", "1900"}, {"DeleteServices", "REMOVE~=\"ALL\"", "2000"}, {"RemoveShortcuts", "", "3200"},
			{"RemoveFiles", "", "3500"}, {"InstallFiles", "", "4000"}, {"CreateShortcuts", standaloneLink, "4500"},
			{"InstallServices", "NOT Installed", "5800"}, {"StartServices", "NOT Installed", "5900"},
			{"RegisterUser", "", "6000"}, {"RegisterProduct", "", "6100"}, {"PublishFeatures", "", "6300"},
			{"PublishProduct", "", "6400"}, {"InstallFinalize", "", "6600"},
		}},
	}
}
