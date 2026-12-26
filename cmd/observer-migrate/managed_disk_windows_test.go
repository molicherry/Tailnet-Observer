//go:build windows && amd64

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

// Keep the supervisor, account and VPN synthetic while exercising the real
// Windows same-volume renames and DPAPI journal. Check directory identity as
// well as the marker so a copied replacement cannot pass as the original.
type managedTestDisk struct {
	*refreshLab
	system nativeWindows
	ids    map[refreshImage]os.FileInfo
}

func (d *managedTestDisk) inspect(ctx context.Context, s refreshSlot) (refreshImage, error) {
	path := d.system.slot(s)
	expected := d.set[s]
	fi, err := os.Lstat(path)
	if expected == (refreshImage{}) && errors.Is(err, os.ErrNotExist) {
		return refreshImage{}, ctx.Err()
	}
	if err != nil || !fi.IsDir() || !expected.valid() || !os.SameFile(fi, d.ids[expected]) {
		return refreshImage{}, errKit
	}
	marker, err := os.ReadFile(filepath.Join(path, "test-image.txt"))
	if err != nil || string(marker) != expected.Manifest {
		return refreshImage{}, errKit
	}
	return expected, ctx.Err()
}

func (d *managedTestDisk) move(ctx context.Context, from, to refreshSlot) error {
	if d.u.running {
		return errNative
	}
	if err := d.system.move(ctx, from, to); err != nil {
		return err
	}
	return d.refreshLab.move(ctx, from, to)
}

func bindManagedDisk(t *testing.T, m *managedLab) *managedTestDisk {
	t.Helper()
	path := windowsfull.TrialPaths{FullDir: filepath.Join(t.TempDir(), "Test Full")}
	d := &managedTestDisk{refreshLab: m.refreshLab, system: nativeWindows{paths: path}, ids: make(map[refreshImage]os.FileInfo)}
	for _, s := range []refreshSlot{liveImage, stagedImage} {
		name := d.system.slot(s)
		if err := os.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(name, "test-image.txt"), []byte(m.set[s].Manifest), 0600); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		d.ids[m.set[s]] = fi
	}
	m.engine.disk = d
	return d
}

func TestManagedWindowsDirectories(t *testing.T) {
	for _, kind := range []windowsfull.ManagedKind{windowsfull.ManagedOwner, windowsfull.ManagedClean} {
		for _, scenario := range []string{"confirm", "rollback", "first-move", "second-move", "occupied", "cancelled", "substituted"} {
			t.Run(string(kind)+"/"+scenario, func(t *testing.T) {
				ctx := t.Context()
				m := newManagedLab(t, kind, false)
				d := bindManagedDisk(t, m)
				r := m.plan(t)
				switch scenario {
				case "cancelled":
					child, stop := context.WithCancel(ctx)
					stop()
					if d.system.move(child, liveImage, priorImage) == nil {
						t.Fatal("moved after cancellation")
					}
				case "occupied":
					if d.system.move(ctx, liveImage, stagedImage) == nil {
						t.Fatal("overwrote occupied destination")
					}
				case "substituted":
					file := filepath.Join(d.system.slot(stagedImage), "test-image.txt")
					if err := os.WriteFile(file, []byte("changed"), 0600); err != nil {
						t.Fatal(err)
					}
					if err := m.engine.beginManaged(ctx, r); err == nil || len(m.transitions) != 0 || m.moves != 0 {
						t.Fatal("changed source allowed service interruption")
					}
					return
				default:
					if scenario == "first-move" {
						m.stopAt = 1
					}
					if scenario == "second-move" {
						m.stopAt = 2
					}
					err := m.engine.beginManaged(ctx, r)
					if m.stopAt != 0 {
						if !errors.Is(err, errKit) || errors.Is(err, errRestore) {
							t.Fatal("interruption did not restore", err)
						}
					} else {
						if err != nil {
							t.Fatal(err)
						}
						record, ok, err := m.engine.private.managedPending()
						if !ok || err != nil {
							t.Fatal("pending", err)
						}
						if scenario == "confirm" {
							err = m.engine.keep(ctx, record)
						} else {
							err = m.engine.restoreManaged(ctx, record, true)
						}
						if err != nil {
							t.Fatal(err)
						}
					}
					m.done(t, scenario == "confirm")
				}
				set, err := m.engine.images(ctx)
				if err != nil {
					t.Fatal(err)
				}
				want := refreshSet{m.old, m.next, {}}
				if scenario == "confirm" {
					want = refreshSet{m.next, {}, m.old}
				}
				if set != want {
					t.Fatal("unexpected final directory identities")
				}
			})
		}
	}
}
