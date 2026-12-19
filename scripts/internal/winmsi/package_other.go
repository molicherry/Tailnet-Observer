//go:build !windows

package winmsi

import (
	"context"
	"errors"
)

func Build(context.Context, string, string, string) error {
	return errors.New("the isolated MSI builder requires a Windows x64 host")
}

func StageDriver(context.Context, string, string) error {
	return errors.New("driver verification requires a Windows x64 host")
}
