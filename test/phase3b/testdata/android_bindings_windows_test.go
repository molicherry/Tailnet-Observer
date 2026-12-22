//go:build windows && integration && androidapp && observer_bindings

// D07 / T33 / T44 / G03. Cross-check the shipped Android DEX, JVM bindings
// and native exports. No Android process, account or VPN is used.
package mobileapp_test

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"flag"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	testAPK   = flag.String("binding-apk", "", "trusted development APK")
	testAAR   = flag.String("binding-aar", "", "independently produced AAR")
	apkDigest = flag.String("binding-apk-sha256", "", "trusted APK receipt")
	aarDigest = flag.String("binding-aar-sha256", "", "trusted AAR receipt")
)

const (
	mobilePkg         = "com/follow/clash/core/mobile/"
	mobileClass       = mobilePkg + "Mobile"
	maxBindingArchive = 160 << 20
)

type boundMethod struct {
	desc   string
	static bool
}

type bindingMethods map[string]boundMethod

func (m bindingMethods) add(class, name, desc string, static bool) error {
	key := class + "." + name
	if _, dup := m[key]; dup || name == "" || !strings.HasPrefix(desc, "(") || !strings.Contains(desc, ")") {
		return errors.New("unexpected binding method or overload")
	}
	m[key] = boundMethod{desc, static}
	return nil
}

func callbackClass(class string) bool {
	return class == mobilePkg+"TunHandler" || class == mobilePkg+"ResultHandler"
}

func jniName(key string) string {
	// No overloaded native methods in this fixed, ASCII gomobile API.
	return "Java_" + strings.NewReplacer("_", "_1", "$", "_00024", "/", "_", ".", "_").Replace(key)
}

func checkedArchive(t *testing.T, file, digest string) *zip.Reader {
	t.Helper()
	meta, err := os.Lstat(file)
	want, decodeErr := hex.DecodeString(digest)
	if err != nil || !meta.Mode().IsRegular() || meta.Size() > maxBindingArchive || decodeErr != nil || len(want) != sha256.Size {
		t.Fatal("expected a regular archive and its trusted SHA-256")
	}
	b, err := os.ReadFile(file)
	got := sha256.Sum256(b)
	if err != nil || !bytes.Equal(got[:], want) {
		t.Fatal("archive receipt mismatch")
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal("invalid Android archive")
	}
	return z
}

func memberBytes(t *testing.T, f *zip.File, limit uint64) []byte {
	t.Helper()
	if f.UncompressedSize64 == 0 || f.UncompressedSize64 > limit {
		t.Fatal("invalid Android member size")
	}
	rc, err := f.Open()
	if err != nil {
		t.Fatal("open Android member")
	}
	b, err := io.ReadAll(io.LimitReader(rc, int64(limit)+1))
	if errors.Join(err, rc.Close()) != nil || uint64(len(b)) != f.UncompressedSize64 {
		t.Fatal("invalid Android member data")
	}
	return b
}

func uniqueMember(t *testing.T, z *zip.Reader, name string) []byte {
	t.Helper()
	var found *zip.File
	for _, f := range z.File {
		if f.Name == name {
			if found != nil {
				t.Fatal("duplicate Android member")
			}
			found = f
		} else if strings.HasSuffix(f.Name, ".dex") {
			t.Fatal("unexpected extra DEX")
		}
	}
	if found == nil {
		t.Fatal("missing Android member")
	}
	return memberBytes(t, found, 16<<20)
}

func loadAligned(p elf.ProgHeader) bool {
	const page = 16 << 10
	return p.Align >= page && p.Align&(p.Align-1) == 0 && p.Off%page == p.Vaddr%page
}

func apkNative(t *testing.T, apk *zip.Reader) map[string]bool {
	t.Helper()
	found := make(map[string]bool)
	libs := make(map[string]bool)
	segments, compressed := 0, 0
	for _, f := range apk.File {
		if !strings.HasSuffix(f.Name, ".so") {
			continue
		}
		if !strings.HasPrefix(f.Name, "lib/arm64-v8a/") || f.Name == "lib/arm64-v8a/libgojni.so" || libs[f.Name] {
			t.Fatal("unexpected Android native layout")
		}
		libs[f.Name] = true
		if f.Method != zip.Store {
			compressed++
		}
		image, err := elf.NewFile(bytes.NewReader(memberBytes(t, f, 128<<20)))
		if err != nil || image.Class != elf.ELFCLASS64 || image.Type != elf.ET_DYN || image.Machine != elf.EM_AARCH64 {
			t.Fatal("expected an ARM64 ELF shared object")
		}
		n := 0
		for _, p := range image.Progs {
			if p.Type != elf.PT_LOAD {
				continue
			}
			if !loadAligned(p.ProgHeader) {
				t.Fatal("incompatible 16 KiB load segment")
			}
			n++
		}
		if n == 0 {
			t.Fatal("library missing load segments")
		}
		segments += n
		if f.Name != "lib/arm64-v8a/libclash.so" {
			continue
		}
		exports, err := image.DynamicSymbols()
		if err != nil {
			t.Fatal("missing dynamic symbols")
		}
		for _, s := range exports {
			if !strings.HasPrefix(s.Name, "Java_") {
				continue
			}
			if s.Section == elf.SHN_UNDEF || elf.ST_TYPE(s.Info) != elf.STT_FUNC || elf.ST_BIND(s.Info) != elf.STB_GLOBAL || elf.ST_VISIBILITY(s.Other) != elf.STV_DEFAULT || found[s.Name] {
				t.Fatal("invalid JNI function export")
			}
			found[s.Name] = true
		}
	}
	if len(libs) != 10 || len(found) == 0 {
		t.Fatal("missing native libraries or JNI exports")
	}
	t.Logf("arm64_libraries=%d compressed=%d aligned_load_segments=%d exported_jni_functions=%d", len(libs), compressed, segments, len(found))
	return found
}

// Package-private go.Seq methods start with "static", unlike their
// public counterparts. Match complete tokens, including the first one.
func bindingDecl(class, line string) (string, bool) {
	before, _, ok := strings.Cut(line, "(")
	if !ok || strings.HasPrefix(line, "descriptor:") {
		return "", false
	}
	parts := strings.Fields(before)
	if len(parts) < 3 {
		return "", false
	}
	modifiers := parts[:len(parts)-2]
	if !bindingKind(class, slices.Contains(modifiers, "native"), slices.Contains(modifiers, "abstract")) {
		return "", false
	}
	return parts[len(parts)-1], slices.Contains(modifiers, "static")
}

func bindingKind(class string, native, abstract bool) bool {
	if callbackClass(class) {
		return abstract && !native
	}
	return native && !abstract
}

func jarBindings(t *testing.T, ctx context.Context, src []byte, file string) (bindingMethods, map[string]bool) {
	t.Helper()
	jar, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	if err != nil {
		t.Fatal("invalid classes.jar")
	}
	classNames := map[string]bool{}
	valid := regexp.MustCompile("^(go/|com/follow/clash/core/mobile/)[A-Za-z0-9_$]+$")
	args := []string{"-p", "-s", "-classpath", file}
	for _, member := range jar.File {
		class, ok := strings.CutSuffix(member.Name, ".class")
		if !ok {
			continue
		}
		if !valid.MatchString(class) || classNames[class] {
			t.Fatal("unexpected binding class")
		}
		classNames[class] = true
		args = append(args, strings.ReplaceAll(class, "/", "."))
	}
	if len(classNames) != 17 {
		t.Fatal("missing binding classes")
	}
	raw, err := exec.CommandContext(ctx, filepath.Join(os.Getenv("JAVA_HOME"), "bin", "javap.exe"), args...).Output()
	if err != nil {
		t.Fatal("javap failed")
	}
	out := bindingMethods{}
	class, name, static := "", "", false
	decl := regexp.MustCompile("(?:^| )(?:class|interface) ([A-Za-z0-9_.$]+)")
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "}" {
			class = ""
			continue
		}
		if m := decl.FindStringSubmatch(line); len(m) == 2 {
			class = strings.ReplaceAll(m[1], ".", "/")
			continue
		}
		if class == "" {
			continue
		}
		if method, isStatic := bindingDecl(class, line); method != "" {
			name, static = method, isStatic
		} else if desc, ok := strings.CutPrefix(line, "descriptor: "); ok && name != "" {
			if !classNames[class] || out.add(class, name, desc, static) != nil {
				t.Fatal("JVM binding signature")
			}
			name = ""
		}
	}
	return out, classNames
}

type dexEvidence struct {
	methods           bindingMethods
	calls             map[string]bool
	classes           map[string]bool
	loaded            bool
	initialized       bool
	mobileTouched     bool
	mobileInitialized bool
}

func dexBindings(t *testing.T, parent context.Context, program, file string, expected map[string]bool) dexEvidence {
	t.Helper()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "-n", "-d", file)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal("dexdump pipe")
	}
	if cmd.Start() != nil {
		if pipe.Close() != nil {
			t.Error("close dexdump")
		}
		t.Fatal("start dexdump")
	}
	d := dexEvidence{methods: bindingMethods{}, calls: map[string]bool{}, classes: map[string]bool{}}
	var class, method, desc, previous string
	constant := regexp.MustCompile("const-string(?:/jumbo)? (v[0-9]+), \"clash\" //")
	var parseErr error
	scan := bufio.NewScanner(pipe)
	scan.Buffer(make([]byte, 64<<10), 2<<20)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if strings.HasPrefix(line, "Class descriptor") {
			parts := strings.Split(line, "'")
			if len(parts) != 3 || len(parts[1]) < 3 || parts[1][0] != 'L' || !strings.HasSuffix(parts[1], ";") {
				parseErr = errors.New("DEX class descriptor")
				break
			}
			class = parts[1][1 : len(parts[1])-1]
			if expected[class] {
				if d.classes[class] {
					parseErr = errors.New("duplicate DEX binding class")
					break
				}
				d.classes[class] = true
			}
			method, desc, previous = "", "", ""
			continue
		}
		if !expected[class] {
			if _, called, ok := strings.Cut(line, ", L"+mobileClass+";."); ok && strings.Contains(line, "invoke-static") {
				if name, _, ok := strings.Cut(called, ":"); ok {
					d.calls[name] = true
				}
			}
			continue
		}
		if strings.HasPrefix(line, "name ") || strings.HasPrefix(line, "type ") {
			parts := strings.Split(line, "'")
			if len(parts) != 3 {
				parseErr = errors.New("malformed DEX member")
				break
			}
			if strings.HasPrefix(line, "name ") {
				method = parts[1]
				desc = ""
				previous = ""
			} else {
				desc = parts[1]
			}
		} else if strings.HasPrefix(line, "access ") && bindingKind(class, strings.Contains(line, "NATIVE"), strings.Contains(line, "ABSTRACT")) {
			if err := d.methods.add(class, method, desc, strings.Contains(line, "STATIC")); err != nil {
				parseErr = err
				break
			}
		}
		if method != "<clinit>" {
			continue
		}
		if class == "go/Seq" {
			if strings.Contains(line, "Ljava/lang/System;.loadLibrary:") {
				register := constant.FindStringSubmatch(previous)
				if d.loaded || len(register) != 2 || !strings.Contains(line, "invoke-static {"+register[1]+"}, Ljava/lang/System;.loadLibrary:(Ljava/lang/String;)V") {
					parseErr = errors.New("invalid loadLibrary argument")
					break
				}
				d.loaded = true
			}
			if strings.Contains(line, "invoke-static {}, Lgo/Seq;.init:()V") && d.loaded {
				d.initialized = true
			}
		} else if class == mobileClass {
			if strings.Contains(line, "invoke-static {}, Lgo/Seq;.touch:()V") {
				d.mobileTouched = true
			}
			if strings.Contains(line, "invoke-static {}, L"+mobileClass+";._init:()V") && d.mobileTouched {
				d.mobileInitialized = true
			}
		}
		previous = line
	}
	if parseErr != nil || scan.Err() != nil {
		cancel()
	}
	if err := errors.Join(parseErr, scan.Err(), cmd.Wait()); err != nil {
		t.Fatal("inspect DEX", err)
	}
	return d
}

func checkBoundary(jar bindingMethods, d dexEvidence, exports map[string]bool) error {
	if !d.loaded || !d.initialized || !d.mobileTouched || !d.mobileInitialized {
		return errors.New("incomplete library initialization")
	}
	if !maps.Equal(jar, d.methods) {
		return errors.New("JVM and DEX signatures differ")
	}
	names := map[string]bool{}
	for key, signature := range jar {
		class, _, ok := strings.Cut(key, ".")
		if !ok {
			return errors.New("missing method owner")
		}
		if callbackClass(class) {
			if jar[mobileClass+"$proxy"+strings.TrimPrefix(key, mobilePkg)] != signature {
				return errors.New("proxy and callback signatures differ")
			}
			continue
		}
		names[jniName(key)] = true
	}
	if !maps.Equal(names, exports) {
		return errors.New("JNI export set differs")
	}
	return nil
}

func TestAndroidPackagedBindings(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	if os.Getenv("ANDROID_HOME") == "" || os.Getenv("JAVA_HOME") == "" {
		t.Fatal("Android SDK and JDK required")
	}
	apk, aar := checkedArchive(t, *testAPK, *apkDigest), checkedArchive(t, *testAAR, *aarDigest)
	work := t.TempDir()
	dexFile, jarFile := filepath.Join(work, "classes.dex"), filepath.Join(work, "classes.jar")
	src := uniqueMember(t, aar, "classes.jar")
	if os.WriteFile(dexFile, uniqueMember(t, apk, "classes.dex"), 0600) != nil || os.WriteFile(jarFile, src, 0600) != nil {
		t.Fatal("write temporary binding inputs")
	}
	tools := filepath.Join(os.Getenv("ANDROID_HOME"), "build-tools", "37.0.0")
	for _, page := range []string{"4", "16"} {
		if exec.CommandContext(ctx, filepath.Join(tools, "zipalign.exe"), "-c", "-P", page, "4", *testAPK).Run() != nil {
			t.Fatal("ZIP alignment check failed")
		}
	}
	dump := filepath.Join(tools, "dexdump.exe")
	if exec.CommandContext(ctx, dump, "-c", dexFile).Run() != nil {
		t.Fatal("DEX checksum")
	}
	methods, classes := jarBindings(t, ctx, src, jarFile)
	native := apkNative(t, apk)
	d := dexBindings(t, ctx, dump, dexFile, classes)
	if !maps.Equal(classes, d.classes) {
		t.Fatalf("binding classes in DEX=%d want=%d", len(d.classes), len(classes))
	}
	if len(methods) != 28 || len(native) != 24 {
		t.Fatalf("unexpected declarations=%d exports=%d", len(methods), len(native))
	}
	if err := checkBoundary(methods, d, native); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"quickSetup", "startTun", "stopTun", "invokeMethod", "setEventListener"} {
		if !d.calls[name] {
			t.Fatal("missing direct application call", name)
		}
	}
	t.Logf("classes=%d declarations=%d native=%d callbacks=%d app_called_methods=%d seq_load_clash=true dex_checksum=true zipalign=4,16", len(classes), len(d.methods), len(native), len(d.methods)-len(native), len(d.calls))
}

func TestAndroidBindingGuards(t *testing.T) {
	if name, static := bindingDecl("go/Seq", "static native void destroyRef(int);"); name != "destroyRef" || !static {
		t.Fatal("lost package-private static flag")
	}
	if name, static := bindingDecl(mobileClass+"$proxyTunHandler", "public native boolean protect(int);"); name != "protect" || static {
		t.Fatal("instance callback classified as static")
	}
	if name, _ := bindingDecl(mobilePkg+"TunHandler", "public native boolean protect(int);"); name != "" {
		t.Fatal("native declaration accepted as a Java callback")
	}
	const key = mobileClass + ".startTun"
	jar := bindingMethods{key: {"(I)Z", true}}
	d := dexEvidence{methods: maps.Clone(jar), loaded: true, initialized: true, mobileTouched: true, mobileInitialized: true}
	exports := map[string]bool{jniName(key): true}
	if jniName(mobileClass+"$proxyTunHandler._init") != "Java_com_follow_clash_core_mobile_Mobile_00024proxyTunHandler__1init" || checkBoundary(jar, d, exports) != nil {
		t.Fatal("valid comparison")
	}
	for _, bad := range []boundMethod{{"()Z", true}, {"(I)Z", false}} {
		d.methods[key] = bad
		if checkBoundary(jar, d, exports) == nil {
			t.Fatal("missed JVM method difference")
		}
	}
	d.methods = maps.Clone(jar)
	if checkBoundary(jar, d, nil) == nil {
		t.Fatal("accepted missing native export")
	}
	d.loaded = false
	if checkBoundary(jar, d, exports) == nil {
		t.Fatal("accepted missing library load")
	}
	d.loaded = true
	const callback = mobilePkg + "TunHandler.protect"
	const proxy = mobileClass + "$proxyTunHandler.protect"
	jar[callback] = boundMethod{"(I)Z", false}
	jar[proxy] = jar[callback]
	exports[jniName(proxy)] = true
	d.methods = maps.Clone(jar)
	if err := checkBoundary(jar, d, exports); err != nil {
		t.Fatal("matching callback and proxy", err)
	}
	jar[proxy] = boundMethod{"(J)Z", false}
	d.methods = maps.Clone(jar)
	if checkBoundary(jar, d, exports) == nil {
		t.Fatal("accepted mismatched callback and proxy in both JVM and DEX")
	}
	if loadAligned(elf.ProgHeader{Align: 4096}) || loadAligned(elf.ProgHeader{Align: 16384, Off: 4096}) {
		t.Fatal("accepted incorrect native alignment")
	}
}
