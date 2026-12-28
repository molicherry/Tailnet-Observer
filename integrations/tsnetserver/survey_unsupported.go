//go:build !linux || android

package main

import "context"

func localRelaySurvey(context.Context, []string) error { return errProfile }
