//go:build observer_web

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLocalAlertProvisioning(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "alert-destination")
	if h, e := loadAlertEndpoint(root); h != nil || e != nil {
		t.Fatal("enabled by default")
	}
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	valid := "example.com\n1.2.3.4\n"
	for _, s := range []string{"", "http://example.com\n1.2.3.4\n", "example.com\n100.64.0.1", valid + "extra\n"} {
		write(s)
		if h, e := loadAlertEndpoint(root); h != nil || e == nil {
			t.Fatal("unsafe config accepted")
		}
	}
	write(valid)
	if h, e := loadAlertEndpoint(root); e != nil || h == nil || h.Host() != "example.com" {
		t.Fatal(e)
	}
	if e := os.Chmod(file, 0644); e != nil {
		t.Fatal(e)
	}
	if h, e := loadAlertEndpoint(root); e == nil || h != nil {
		t.Fatal("permissions")
	}
	if e := os.Chmod(file, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Link(file, file+".other"); e != nil {
		t.Fatal(e)
	}
	if h, e := loadAlertEndpoint(root); e == nil || h != nil {
		t.Fatal("alias")
	}
}
