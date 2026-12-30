package windowsfull

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

// DesktopFiles is the complete, flat inventory that can be installed beside
// a signed Full directory. No driver, service, user profile or recovery code.
func DesktopFiles() []string {
	return []string{desktopName, monitorName, "Desktop-Notices.txt", "Go-LICENSE.txt",
		"Tailscale-LICENSE.txt", "Tailscale-Notices.md", "Tailscale-PATENTS.txt",
		"Tailscale-Windows.md", "Wails-LICENSE.txt", "BUILD.txt"}
}

func desktopDigest(ctx context.Context, src fs.FS, name string) (sum [32]byte, err error) {
	f, err := src.Open(name)
	if err != nil {
		return sum, errTrial
	}
	defer func() {
		if f.Close() != nil {
			err = errTrial
		}
	}()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 64<<20 {
		return sum, errTrial
	}
	h := sha256.New()
	buf := make([]byte, 64<<10)
	var n int64
	for ctx.Err() == nil {
		count, readErr := f.Read(buf)
		n += int64(count)
		if n > info.Size() {
			return sum, errTrial
		}
		if _, err := h.Write(buf[:count]); err != nil {
			return sum, errTrial
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil || count == 0 {
			return sum, errTrial
		}
	}
	if n != info.Size() || ctx.Err() != nil {
		return sum, errTrial
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

// PinDesktop compares the actual files to the outer signature's embedded
// payload. A build tag or an existing directory alone never authorizes launch.
func (l *TrialLock) PinDesktop(ctx context.Context, dir string, embedded fs.FS) error {
	if embedded == nil {
		return errTrial
	}
	return l.pinDesktopFiles(ctx, dir, embedded, nil)
}

// Desktop21h is a closed allowlist from the signed 21h BUILD.txt. It can
// authorize archiving this exact prior release, never a launch or a merge.
func Desktop21h() map[string]string {
	return map[string]string{
		"Observer-Desktop.exe":    "4f6208c0d5afee209006a852af91924524811e2284612645757d1c33fbbfeaac",
		"observer-agent-full.exe": "72b6d2a5b9ee24c637edfe6c3949ef9773d451b9cee967271a091252e31dab80",
		"Desktop-Notices.txt":     "d3f8f7285819d2dd0a406e3537ab9be6c2b5c3eb9f4ed139b95d9dcb19de4b1d",
		"Go-LICENSE.txt":          "911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad",
		"Tailscale-LICENSE.txt":   "a7ca6186a7963a0a60740f6047760eecd7a0234e8c38bd7e1e0bbcb324bda45b",
		"Tailscale-Notices.md":    "73f5be3bc5db0ddc4141b9b702595a2c5908d6cb2913c0e3c5184b918bcafed1",
		"Tailscale-PATENTS.txt":   "debc5ca73d082a6c7de743fecdba6f75deafdf9200acfbddeb8ca32d66e6e128",
		"Tailscale-Windows.md":    "6498be82d4908e06a462b1a9483ef8e8b64ba9a1f0ccfa3d2f74645f82de5055",
		"Wails-LICENSE.txt":       "cede95c28e6e9d67d1c1e49e8ba3c20250c7d4080c3faca1579b6732327ae40d",
		"BUILD.txt":               "3ac9b122f21efca1454da6e3e815d1916385d750832354e5e4154680254dcd6a",
	}
}

// Desktop22b has the same notices as 21h. Match the entire signed set,
// including both binaries and their build record, as a single release.
func Desktop22b() map[string]string {
	files := Desktop21h()
	files[desktopName] = "44a72bc739a43bd67cb9987af37aaafb0560333c2f01395f46ad55206892fdb1"
	files[monitorName] = "e97f404a5bcd8ef957587394624ca093bd47afd5c8c2070583013f202e565f8d"
	files["BUILD.txt"] = "d5febe90ec0e73e54c98d84b3b5951b83fc3753a1f2b5e5eff039e8a73c00a43"
	return files
}

// Desktop22d is the signed single-file delivery, not the unsigned 22c
// input. Only this exact ten-file set can be archived as 22d.
func Desktop22d() map[string]string {
	files := Desktop22b()
	files[desktopName] = "100d1c0ff2fb3f6df45e161dd809d6ff4ed9060295255ff30e133ba2f9d42ea3"
	files[monitorName] = "6161d1a15c81357c250d80d606f4475494690ec9a039caaf6625376dd0574567"
	files["BUILD.txt"] = "cf9a4055b11ee47d97006ee87ad01f511289831e0aef5deae69e88f910c1251b"
	return files
}

// Desktop22e pins the ten entries of the signed 22e desktop inventory.
func Desktop22e() map[string]string {
	files := Desktop22d()
	files[desktopName] = "88f4dd9085abcf1780f5a53f94cafefd1a0d53679dad46b66bd29277fc0ece34"
	files[monitorName] = "38300e2792e6783f8f3337f40a84f69fa55c013c11f7af82e7b0c413e8944404"
	files["BUILD.txt"] = "f3f7dc8794dd80cbfa7241a8882f6edfb313ae67cc870dbddab6abe69b44b54b"
	return files
}

// Desktop23a is the signed paged desktop. Keep all three changed hashes
// together. A partial or reconstructed historical package is not trusted.
func Desktop23a() map[string]string {
	files := Desktop22e()
	files[desktopName] = "148e755083daf6c17bcdf65c13f2e48dad2ef4056864d72c574b7261eea4d6fd"
	files[monitorName] = "166e6251e800e6e5e731f09e710a428b1b520b243da2ff865b75ebe5d9d945b1"
	files["BUILD.txt"] = "97a971cd669f0f446a671d12328d2d6295fd327ea5265e16869f3c1f7e8d170f"
	return files
}

// Desktop23b is the independently signed desktop with the machine label.
// Its collector and build record must match the same release as the UI.
func Desktop23b() map[string]string {
	files := Desktop23a()
	files[desktopName] = "58a6b2e15e30a5a24c2d2b74ba15f976dd93476ac06093695c84f618ae75ef50"
	files[monitorName] = "9480b8ffa7473c97e535ccd83ac636d48649fad429fbbfa8124e2ecfb1409721"
	files["BUILD.txt"] = "89ec94591d9af2541730fbc76c5759c7887ddc29173b77abbfd3994679c5ab65"
	return files
}

// Desktop23c pins the signed package with per-user monitoring preferences.
// A prior installation must match the entire set before it can be archived.
func Desktop23c() map[string]string {
	files := Desktop23b()
	files[desktopName] = "47bc46cdde5297e055a9362f67fa3815e0d594af4559fd244ef7d5400614585b"
	files[monitorName] = "449152ce06c2cc04b1cccded7a8233cbba61d40f211f09ae53d80414b8a77801"
	files["BUILD.txt"] = "23c408e98c407e500e2c9376a292e8e9a54e6cc2a6340ed3ecce1ca40a7ef1d7"
	return files
}

// Desktop23d pins the signed desktop with the integrated device list.
// Keep the original collector and notices in the same inventory.
func Desktop23d() map[string]string {
	files := Desktop23c()
	files[desktopName] = "842cbb5a1b6ff08d10eed2849b6df19c92d323e2ba14566188ca003dd78e5847"
	files[monitorName] = "111dec6912769734275ba7bb094b90a07d944fb057295a9f6e8d5f00e2cfe999"
	files["BUILD.txt"] = "a63c1172ed77959a1b7532284f7d655154f8f89d3929647e8deb86f735e55942"
	return files
}

// Desktop23e was the last signed desktop before the passive Full update.
func Desktop23e() map[string]string {
	files := Desktop23d()
	files[desktopName] = "f465139a6a860fa67dc67edb837a14506355da19fb11fc31748c984871b25452"
	files[monitorName] = "ed6140777f97b38bc696501f992e331aa4e8b211658262bb163947c94a516b1c"
	files["BUILD.txt"] = "72791d3fdf8f6c1f198bf4311e1742b8a07412ba1d77a1b32a31e6dfa36a3235"
	return files
}

func Desktop23f() map[string]string {
	files := Desktop23e()
	files[desktopName] = "61fd2d830103160ee2ed9999e25627d4d373186a58f5396737365bbc22024ce6"
	files[monitorName] = "6add05588d587a79de545f429c91d1762ffc1b535e6de2b2ef9565c5249c4430"
	files["Tailscale-Notices.md"] = "507dafb4b3d9785803896f2c4d785b99448258c2cddce2c5a25123f5b9848189"
	files["BUILD.txt"] = "5bd043bd79496db1f67d5a50c971df71f22879515e6e8f26648bb76beec9e5b8"
	return files
}

// Desktop24a shares the frontend and notices with 23f R2/R3. Both signed
// Go executables changed together. Never accept just one of the two.
func Desktop24a() map[string]string {
	files := Desktop23f()
	files[desktopName] = "5a80f9fe584c1d4ac3728d366e0e3637327d53450871bf8b6c4bbf4a56c28127"
	files[monitorName] = "2151ce62001aa4bc68f55b3df043805660b4f471582fb9c2a4b24be1b7c05b35"
	return files
}

// Desktop24b is the last signed desktop that detaches the notification
// window before the main process has acknowledged a normal exit.
func Desktop24b() map[string]string {
	files := Desktop24a()
	files[desktopName] = "b909b6bc52e62fcb7504b37022eb2c7b3832646fee70de58189256ff8241e652"
	files[monitorName] = "56ad49cc24cf928fa77fab14372f184bebdc83551bc158dbae7b2c33079f857a"
	files["BUILD.txt"] = "4684ec352b57949e7ef860ba06dc336898a96df7b7fd3a2c3460400914382cfd"
	return files
}

// Desktop24c kept 24b's notices and identical build record. Both new
// executables were independently read back from the sealed setup.
func Desktop24c() map[string]string {
	files := Desktop24b()
	files[desktopName] = "77903b6405325e8e16986fc28ea09ba5e72a520e1cff73c0589c70ea0a28c2f4"
	files[monitorName] = "dc13e9416cbefff222d710a9f6f64a46d540188ce702f8e9a34768a0fa271090"
	return files
}

// Desktop24d changed both executables. The other eight files were
// identical in the verified inventory of the sealed setup.
func Desktop24d() map[string]string {
	files := Desktop24c()
	files[desktopName] = "8588184129c6d3a6180851d6992adbf240a2473d2bf168c3a3f6f20662cb3d7e"
	files[monitorName] = "00b0ea81be5611746904cd6087bf625f2fea2e1e2bb270ff242b467ac0f95c5e"
	return files
}

// Desktop25c identifies all ten members in the verified single-file setup,
// including the UI's own build record rather than the daemon's BUILD.txt.
func Desktop25c() map[string]string {
	return map[string]string{
		desktopName:             "8b69fe42bee7b6cafb87da7a8f1187e08b6da18befbe9d6bb62b1ce01408e9a3",
		monitorName:             "5b13324e432fada6c6dc366e9e488533a2ccb39a59ecb149a0d560cdd1fabe31",
		"Desktop-Notices.txt":   "d3f8f7285819d2dd0a406e3537ab9be6c2b5c3eb9f4ed139b95d9dcb19de4b1d",
		"Go-LICENSE.txt":        "911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad",
		"Tailscale-LICENSE.txt": "a7ca6186a7963a0a60740f6047760eecd7a0234e8c38bd7e1e0bbcb324bda45b",
		"Tailscale-Notices.md":  "507dafb4b3d9785803896f2c4d785b99448258c2cddce2c5a25123f5b9848189",
		"Tailscale-PATENTS.txt": "debc5ca73d082a6c7de743fecdba6f75deafdf9200acfbddeb8ca32d66e6e128",
		"Tailscale-Windows.md":  "6498be82d4908e06a462b1a9483ef8e8b64ba9a1f0ccfa3d2f74645f82de5055",
		"Wails-LICENSE.txt":     "cede95c28e6e9d67d1c1e49e8ba3c20250c7d4080c3faca1579b6732327ae40d",
		"BUILD.txt":             "a79905ff9fd1d725dff5d1eea3241b604d541fe5c50d0cce71d2b0e51c0da418",
	}
}

// Desktop25d matches the complete companion from the signed 25d installer.
func Desktop25d() map[string]string {
	files := Desktop25c()
	files[desktopName] = "222913a8bc18eea71e0794466c3689b723b9a1f284f59c66a8deb5712565295e"
	files[monitorName] = "e698c60a60b3f0620d65b56ec4b7aec3dee0495c2d08144ab907a0186bf741e0"
	files["Wails-LICENSE.txt"] = "70f2f640bb4c50423b49c25c71f58c100fb24f177fd2c99580e829e3e4427169"
	files["BUILD.txt"] = "006163900b7d4da6e7672e2cdd0f6ca50a8738e4da22101cbae79c6765e0f344"
	return files
}

// Desktop25e pins both binaries from the verified 25e setup. Its build
// record and third-party notices are byte-identical to those in 25d.
func Desktop25e() map[string]string {
	files := Desktop25d()
	files[desktopName] = "bd81a3b11aba0561a35818118369db422b5c6095992a0739734a2f2ae8ae45ff"
	files[monitorName] = "d66270cdb15ee8a0cc873b8d8450fafe2d81dbe222cf856cf45875cda09b9d9a"
	return files
}

// Desktop25f verifies the previous discovery-enabled desktop as a set.
// Its two programs and UI build record must all belong to this release.
func Desktop25f() map[string]string {
	files := Desktop25e()
	files[desktopName] = "d7909f32f4d43672d2ef637a99b84c0ec9b49a3460857654462531cda880d986"
	files[monitorName] = "d8219dd8d443168ea402dbc55fc0d8b6083b7b84428c05953556f7312da7e21a"
	files["BUILD.txt"] = "f6d22a9c93c7433b31bea6577ab4d6fae6d6d0104d2e310dadda5d1f95efbef0"
	return files
}

// 25g used the same build record as 25f, but both programs changed.
func Desktop25g() map[string]string {
	files := Desktop25f()
	files[desktopName] = "331838450ead3cb48dd316b0248f7c4c5735323e3cf7a39791f3cd9bd640c5fd"
	files[monitorName] = "2a62d0e86cdfd6680cba4aec105e22cd29749fdd71ddd3a2e54432e13e40ed4a"
	return files
}

// Desktop25h is the first signed service-capable desktop. The installed
// core and the standalone desktop have separate inventories.
func Desktop25h() map[string]string {
	files := Desktop25g()
	files[desktopName] = "e39541fea0a8ad958df6a58e28d3df1f7ce7aabbce97a862486c79c013fdecd3"
	files[monitorName] = "96780fdba1e22e68519de622fca9547b37f83d67bed53c803ea9d1f917e17a12"
	files["BUILD.txt"] = "91d994f35acaa8dbf2add4e7ef84319c68ac15c3a7885214b83dc58655297481"
	return files
}

// Desktop25hR4 is the separately sealed service revision. The displayed
// version is shared with 25h, but the files and rollback directory are not.
func Desktop25hR4() map[string]string {
	files := Desktop25h()
	files[desktopName] = "faf5bf1c797260bc0b2f15eefa961b9aa9d5a3ac410ae0aa2c29b551db5a31c5"
	files[monitorName] = "756ce7d52e11660899fd16876ea0bf30c1e19b37fdd548772202d69d8e0ad3d6"
	files["BUILD.txt"] = "f92f8197253414af4173bc4a840a05e7ee2f966abaa56f12514e73e4a1f92a2b"
	return files
}

// Desktop25i pins the complete companion from the signed guided installer.
// Its third-party notices are byte-identical to the 25h R4 inventory.
func Desktop25i() map[string]string {
	files := Desktop25hR4()
	files[desktopName] = "d5b2857f482a9e049603020af17c32ffb090ba75be15753c446a4f90b4776b15"
	files[monitorName] = "338e58485b0546c4759a1f35a6d730b6c3a915c040e2e5135110ec7ed90a0243"
	files["BUILD.txt"] = "4705d6cae5492ae01bcabda0cd84b091ea48f3794287b53e0077bb95ff910ac3"
	return files
}

func desktopRelease(files map[string]string) (string, error) {
	switch {
	case maps.Equal(files, Desktop21h()):
		return "21h", nil
	case maps.Equal(files, Desktop22b()):
		return "22b", nil
	case maps.Equal(files, Desktop22d()):
		return "22d", nil
	case maps.Equal(files, Desktop22e()):
		return "22e", nil
	case maps.Equal(files, Desktop23a()):
		return "23a", nil
	case maps.Equal(files, Desktop23b()):
		return "23b", nil
	case maps.Equal(files, Desktop23c()):
		return "23c", nil
	case maps.Equal(files, Desktop23d()):
		return "23d", nil
	case maps.Equal(files, Desktop23e()):
		return "23e", nil
	case maps.Equal(files, Desktop23f()):
		return "23f", nil
	case maps.Equal(files, Desktop24a()):
		return "24a", nil
	case maps.Equal(files, Desktop24b()):
		return "24b", nil
	case maps.Equal(files, Desktop24c()):
		return "24c", nil
	case maps.Equal(files, Desktop24d()):
		return "24d", nil
	case maps.Equal(files, Desktop25c()):
		return "25c", nil
	case maps.Equal(files, Desktop25d()):
		return "25d", nil
	case maps.Equal(files, Desktop25e()):
		return "25e", nil
	case maps.Equal(files, Desktop25f()):
		return "25f", nil
	case maps.Equal(files, Desktop25g()):
		return "25g", nil
	case maps.Equal(files, Desktop25h()):
		return "25h", nil
	case maps.Equal(files, Desktop25hR4()):
		return "25h-r4", nil
	case maps.Equal(files, Desktop25i()):
		return "25i", nil
	default:
		return "", errTrial
	}
}

// PinPreviousDesktop returns only a verified revision suitable for archival.
func (l *TrialLock) PinPreviousDesktop(ctx context.Context, dir string) (string, error) {
	files := make(map[string]string)
	if err := l.pinDesktopFiles(ctx, dir, nil, files); err != nil {
		return "", err
	}
	return desktopRelease(files)
}

func (l *TrialLock) pinDesktopFiles(ctx context.Context, dir string, embedded fs.FS, previous map[string]string) error {
	names := DesktopFiles()
	if l == nil || ctx.Err() != nil || l.pin(ctx, dir, names) != nil {
		return errTrial
	}
	actual := os.DirFS(dir)
	sources := []fs.FS{actual}
	if embedded != nil {
		sources = append(sources, embedded)
	}
	for _, src := range sources {
		files, err := fs.ReadDir(src, ".")
		if err != nil || len(files) != len(names) {
			return errTrial
		}
		for _, entry := range files {
			if !entry.Type().IsRegular() {
				return errTrial
			}
		}
	}
	for _, name := range names {
		have, err := desktopDigest(ctx, actual, name)
		if err != nil {
			return errTrial
		}
		if embedded == nil {
			if previous == nil {
				return errTrial
			}
			previous[name] = hex.EncodeToString(have[:])
			continue
		}
		want, err := desktopDigest(ctx, embedded, name)
		if err != nil || want != have {
			return errTrial
		}
	}
	if !kitFile(filepath.Join(dir, desktopName), "github.com/molicherry/Tailnet-Observer/desktop", "desktop,production,ts_omit_logtail") ||
		!kitFile(filepath.Join(dir, monitorName), "github.com/molicherry/Tailnet-Observer/integrations/tsnetserver", "ts_omit_logtail,observer_windows_full") {
		return errTrial
	}
	return ctx.Err()
}

// PinCleanDesktopHost accepts only the service and driver recorded in the
// verified clean MSI's bill of materials. Never accept a migration daemon here.
func (l *TrialLock) PinCleanDesktopHost(ctx context.Context, dir string, core, driver [32]byte, toolchain string) error {
	if toolchain != release.WindowsGo && toolchain != release.WindowsLegacyGo {
		return errTrial
	}
	names := []string{"tailscaled.exe", "wintun.dll"}
	if l == nil || ctx.Err() != nil || l.pin(ctx, dir, names) != nil {
		return errTrial
	}
	for i, want := range [][32]byte{core, driver} {
		have, err := desktopDigest(ctx, os.DirFS(dir), names[i])
		if err != nil || have != want {
			return errTrial
		}
	}
	info, err := buildinfo.ReadFile(filepath.Join(dir, names[0]))
	if err != nil || info.GoVersion != toolchain ||
		!kitBuild(info, "tailscale.com/cmd/tailscaled", "ts_omit_logtail,observer_full") ||
		CheckPackageDriver(ctx, dir) != nil {
		return errTrial
	}
	return ctx.Err()
}
