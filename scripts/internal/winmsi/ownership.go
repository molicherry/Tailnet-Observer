package winmsi

import (
	"crypto/sha256"
	"fmt"
	"slices"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

// This package has a separate ProductCode. It registers files already
// protected and pinned by the signed, elevated launcher. It has neither
// an InstallFiles action nor a cabinet, repair path or executable CA.
// No ownership plan changes the independent clean-install launch gate.
const (
	ownerInputs  = supplied + " OR OWNERSTAGE OR RECOVERYIMAGE OR RECOVERYTYPE OR STOCKOWNER OR STOCKBUNDLE OR MatchedGuard"
	ownerReady   = "NOT Installed AND OWNERSTAGE AND KITROOT AND CLIENTSTATE AND NOT SERVICEIMAGE AND NOT SERVICETYPE AND NOT STOCKOWNER AND NOT STOCKBUNDLE AND RECOVERYIMAGE AND RECOVERYTYPE"
	guardMatches = "RECOVERYIMAGE AND MatchedGuard AND RECOVERYIMAGE ~= MatchedGuard"
	guardSlots   = 5
)

// Each of the fixed recovery locations has two possible registry encodings.
// Test pairs separately to fit the 255-character MSI condition columns.
// Only type 51 (private property) actions may set the match.
func guardPair(slot int) string {
	return fmt.Sprintf("RECOVERYIMAGE ~= ExpectedGuard%d OR RECOVERYIMAGE ~= ExpandedGuard%d", slot, slot)
}

func ownershipNames() []string {
	return append(slices.Clone(payload), release.Manifest, release.Signature, release.Sums)
}

func ownershipTables(files []file) []table {
	plan := tables(files)
	plan = slices.DeleteFunc(plan, func(t table) bool { return t.Name == "Shortcut" })
	for i, t := range plan {
		rows := t.Rows
		switch t.Name {
		case "Property":
			rows = [][]string{
				{"ProductCode", release.WindowsOwnerProduct}, {"UpgradeCode", release.WindowsOwnerUpgrade},
				{"ProductName", release.WindowsOwnerName}, {"ProductVersion", release.WindowsCoreBase},
				{"ProductLanguage", "1033"}, {"Manufacturer", "Tailnet Observer"}, {"ALLUSERS", "1"},
				{"ARPNOMODIFY", "1"}, {"ARPNOREPAIR", "1"},
			}
		case "Component":
			for j, row := range rows {
				row[1] = release.WindowsOwnerComponent(files[j].Name)
			}
		case "Feature":
			rows[0][3] = "Manage the verified Observer service on this computer"
		case "Media":
			rows[0][3] = ""
		case "ServiceInstall":
			rows[0][7] = "Dnscache[~]iphlpsvc[~]netprofm[~]WinHttpAutoProxySvc[~][~]"
		case "ServiceControl":
			// The guardian is never replaced or started here. Its image
			// must also match before uninstall can remove its registration.
			rows = append(rows, []string{"Guardian", "TailnetObserverRecovery", "160", "", "1", rows[0][5]})
		case "DrLocator":
			rows = append(rows, []string{"OwnershipStage", "", "[ProgramFiles64Folder]" + release.WindowsOwnerStage, "0"})
		case "RegLocator":
			rows = append(rows,
				[]string{"GuardImage", "2", `SYSTEM\CurrentControlSet\Services\TailnetObserverRecovery`, "ImagePath", "18"},
				[]string{"GuardType", "2", `SYSTEM\CurrentControlSet\Services\TailnetObserverRecovery`, "Type", "18"},
				[]string{"OfficialProduct", "2", `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\` + release.WindowsStock1066Product, "WindowsInstaller", "18"},
				[]string{"BundledProduct", "2", `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\` + release.WindowsStock1047Product, "WindowsInstaller", "18"})
		case "AppSearch":
			rows = append(rows, []string{"OWNERSTAGE", "OwnershipStage"}, []string{"RECOVERYIMAGE", "GuardImage"}, []string{"RECOVERYTYPE", "GuardType"}, []string{"STOCKOWNER", "OfficialProduct"}, []string{"STOCKBUNDLE", "BundledProduct"})
		case "CustomAction":
			rows[1][3] = "Only complete removal is supported. Use verified Observer setup for maintenance."
			for slot := 1; slot <= guardSlots; slot++ {
				label, suffix := fmt.Sprint(slot), ""
				if slot != 1 {
					suffix = " v" + label
				}
				cmd := `"[ProgramFiles64Folder]Tailnet Observer Recovery` + suffix + `\observer-migrate.exe" windows guard`
				rows = append(rows, []string{"GuardQuoted" + label, "51", "ExpectedGuard" + label, cmd},
					[]string{"GuardExpanded" + label, "51", "ExpandedGuard" + label, "#%" + cmd},
					[]string{"GuardMatch" + label, "51", "MatchedGuard", "[RECOVERYIMAGE]"})
			}
		case "LaunchCondition":
			rows[1] = []string{"Installed OR (" + ownerReady + ")", "Use the verified Observer setup to convert an existing installation."}
			rows = append(rows,
				[]string{"(Installed AND NOT RECOVERYIMAGE AND NOT RECOVERYTYPE) OR (" + guardMatches + ")", "The recovery service image has changed."},
				[]string{"NOT STOCKOWNER AND NOT STOCKBUNDLE", "The original service is still registered."},
				[]string{"Installed OR (Privileged AND NOT REINSTALL AND NOT REMOVE AND NOT PATCH AND NOT TRANSFORMS AND NOT DISABLEROLLBACK AND NOT RollbackDisabled AND NOT MsiSystemRebootPending)", "Only the signed setup can perform a guarded conversion."})
		case "InstallExecuteSequence":
			rows = slices.DeleteFunc(rows, func(r []string) bool {
				return r[0] == "InstallFiles" || r[0] == "CreateShortcuts" || r[0] == "RemoveShortcuts"
			})
			for _, r := range rows {
				switch r[0] {
				case "GuardInputs":
					r[1] = ownerInputs
				case "RemoveFiles":
					r[1] = `Installed AND REMOVE~="ALL"`
				}
			}
			for slot := 1; slot <= guardSlots; slot++ {
				label, seq := fmt.Sprint(slot), 1050+3*slot
				rows = append(rows, []string{"GuardQuoted" + label, "", fmt.Sprint(seq)},
					[]string{"GuardExpanded" + label, "", fmt.Sprint(seq + 1)},
					[]string{"GuardMatch" + label, guardPair(slot), fmt.Sprint(seq + 2)})
			}
		}
		plan[i].Rows = rows
	}
	return plan
}

// Changing the inventory or the SQL tables also changes the package code.
// The portable signed launcher includes the entire MSI, not its path.
func ownershipCode(plan []table) (string, error) {
	hash := sha256.New()
	for _, t := range plan {
		data, err := t.text()
		if err != nil {
			return "", err
		}
		if _, err := fmt.Fprintf(hash, "%d/", len(data)); err != nil {
			return "", err
		}
		if _, err := hash.Write(data); err != nil {
			return "", err
		}
	}
	return guid(hash.Sum(nil)[:16]), nil
}
