//go:build !windows

package main

import "os"

// turnOnEscapeCodes has something to do on Windows only.
func turnOnEscapeCodes(*os.File) (restore func(), err error) { return func() {}, nil }
