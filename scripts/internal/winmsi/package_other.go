//go:build !windows

package winmsi

import (
	"context"
	"errors"
)

func Build(context.Context, string, string, string) error {
	return errors.New("the isolated MSI builder requires a Windows x64 host")
}
