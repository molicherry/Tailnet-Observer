package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type apkSample struct {
	name string
	data []byte
	mode os.FileMode
}

func apkTestZIP(t *testing.T, parts ...apkSample) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, p := range parts {
		h := &zip.FileHeader{Name: p.name, Method: zip.Store}
		h.SetMode(p.mode)
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(p.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestAPKLayout(t *testing.T) {
	l, err := apkLayout()
	if err != nil {
		t.Fatal(err)
	}
	var libs, metas, clients, unknown int
	for name, v := range l {
		switch {
		case strings.HasSuffix(name, ".so"):
			libs++
		case strings.HasSuffix(name, ".version"):
			metas++
		case strings.HasSuffix(name, ".properties"):
			clients++
		}
		if v == "unknown" {
			if name != unresolvedVersion {
				t.Fatal("wrong unresolved version")
			}
			unknown++
		}
	}
	if libs != 10 || metas != 71 || clients != 17 || unknown != 1 || len(apkNotices) != 6 {
		t.Fatal("review the declared file set")
	}
	if _, ok := l[apkCore]; !ok {
		t.Fatal("missing Go core")
	}
}

func TestAPKMemberScope(t *testing.T) {
	ctx := t.Context()
	one := apkSample{"classes.dex", []byte("dex"), 0600}
	l := map[string]string{one.name: ""}
	// aapt2 may generate case-distinct resource names. Nothing is extracted.
	data := apkTestZIP(t, one, apkSample{name: "res/x.xml"}, apkSample{name: "res/X.xml"})
	got, err := apkEntries(ctx, data, l)
	if err != nil || len(got) != 1 || got[one.name] == nil {
		t.Fatal("wrong member list", err)
	}
	if _, err := apkEntries(ctx, data, map[string]string{apkCore: ""}); !errors.Is(err, errAPK) {
		t.Fatal("missing core")
	}
	for _, item := range []apkSample{
		one, {name: "../other"}, {name: "/other"}, {name: "a//b"}, {name: "res/link", mode: os.ModeSymlink},
		{name: "lib/extra"}, {name: "a.dll.so"}, {name: "other.DEX"}, {name: "NOTICE-2"},
		{name: "app/version.version"}, {name: "extra.properties"}, {name: "classes.jar"},
		{name: "androidmanifest.XML"}, {name: "res\\x"},
	} {
		if _, err := apkEntries(ctx, apkTestZIP(t, one, item), l); !errors.Is(err, errAPK) {
			t.Fatalf("accepted %q", item.name)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := apkInventory(canceled, data); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	dir := t.TempDir()
	src, out := filepath.Join(dir, "private-fixture.apk"), filepath.Join(dir, "out.json")
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	var diag bytes.Buffer
	if code := command(ctx, []string{"-apk", src, "-out", out}, &diag); code != 1 || strings.Contains(diag.String(), "private-fixture") {
		t.Fatal("wrong diagnostic")
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial output")
	}
}

func TestAPKVersionEvidence(t *testing.T) {
	l, err := apkLayout()
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{
		"META-INF/androidx.activity_activity.version": "1.13.0\n",
		"META-INF/kotlinx_coroutines_android.version": "1.11.0",
		unresolvedVersion:                "task ':arch:core:core-runtime:writeVersionFile' property 'version'\n",
		"firebase-components.properties": "version=16.1.0\nclient=firebase-components\nfirebase-components_client=16.1.0\n",
	} {
		cases := []string{raw, raw + "extra", "0.0.0\n", strings.Repeat("x", 257)}
		if strings.HasSuffix(name, ".properties") {
			cases = append(cases, strings.Replace(raw, "client=", "client=other", 1), strings.Replace(raw, "16.1.0", "16.1.1", 1))
		}
		for _, v := range cases {
			r := apkTestZIP(t, apkSample{name: name, data: []byte(v)})
			es, err := apkEntries(t.Context(), r, map[string]string{name: l[name]})
			if err != nil {
				t.Fatal(err)
			}
			part, err := apkFile(t.Context(), name, l[name], es[name])
			if v != raw {
				if err == nil {
					t.Fatal("mismatched marker accepted", name)
				}
				continue
			}
			if err != nil || part.Type != "file" || part.Name != name || part.Version != "" || len(part.Hashes) != 1 || part.Hashes[0].Content != digestHex([]byte(v)) ||
				len(part.Properties) != 1 || part.Properties[0].Name != "observer:declared-version" || part.Properties[0].Value != l[name] {
				t.Fatal("wrong version evidence", name, err)
			}
		}
	}
}

func TestAPKFlutterNotices(t *testing.T) {
	pack := func(raw []byte) []byte {
		t.Helper()
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		if _, err := w.Write(raw); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	body := []byte("synthetic license text")
	z := pack(body)
	if hash, err := flutterDigest(t.Context(), z); err != nil || hash != digestHex(body) {
		t.Fatal("wrong notice bytes")
	}
	for _, bad := range [][]byte{body, z[:len(z)-1], pack(nil), pack(make([]byte, 4<<20+1))} {
		if _, err := flutterDigest(t.Context(), bad); !errors.Is(err, errAPK) {
			t.Fatal("accepted invalid notice")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := flutterDigest(ctx, z); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	for name := range apkNotices {
		data := apkTestZIP(t, apkSample{name: name, data: z})
		files, err := apkEntries(t.Context(), data, map[string]string{name: ""})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := apkFile(t.Context(), name, "", files[name]); !errors.Is(err, errAPK) {
			t.Fatalf("unreviewed text in %s", name)
		}
	}
}

func TestAPKHeaders(t *testing.T) {
	dex := make([]byte, 112)
	copy(dex, "dex\n037\x00")
	for off, v := range map[int]uint32{32: 112, 36: 112, 40: 0x12345678} {
		binary.LittleEndian.PutUint32(dex[off:], v)
	}
	so := elf.Header64{Type: uint16(elf.ET_DYN), Machine: uint16(elf.EM_AARCH64), Version: 1, Ehsize: 64}
	copy(so.Ident[:], "\x7fELF\x02\x01\x01")
	var native bytes.Buffer
	if err := binary.Write(&native, binary.LittleEndian, so); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"classes.dex": dex, apkCore: native.Bytes(),
		"AndroidManifest.xml": {3, 0, 8, 0, 8, 0, 0, 0},
		"resources.arsc":      {2, 0, 12, 0, 12, 0, 0, 0, 1, 0, 0, 0},
	} {
		if !apkCodeHeader(name, data) || apkCodeHeader(name, data[:len(data)-1]) {
			t.Fatal("layout", name)
		}
		r := apkTestZIP(t, apkSample{name: name, data: data})
		es, err := apkEntries(t.Context(), r, map[string]string{name: ""})
		if err != nil {
			t.Fatal(err)
		}
		if part, err := apkFile(t.Context(), name, "", es[name]); err != nil || part.Hashes[0].Content != digestHex(data) {
			t.Fatal("code evidence", name, err)
		}
	}
	native.Bytes()[18] = byte(elf.EM_X86_64)
	if apkCodeHeader(apkCore, native.Bytes()) {
		t.Fatal("accepted other architecture")
	}
}
