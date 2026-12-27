//go:build windows && !amd64

package main

import "context"

// The supported migration package and its previous inventories are x64.
func (nativeWindows) previousUpdate(context.Context, string, refreshImage, winRecord) error {
	return errKit
}
