package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

// Path returns where the config file is on the given operating system, named as
// in runtime.GOOS. The file may not exist. PORTHOLE_CONFIG is returned as it
// is, so the result is relative when that is.
func Path(goos string, getenv func(string) string) (string, error) {
	if path := getenv("PORTHOLE_CONFIG"); path != "" {
		return path, nil
	}
	dir, err := baseDir(goos, getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "porthole", "config.yaml"), nil
}

// baseDir is the directory that holds one directory per program. It is not
// os.UserConfigDir, which returns ~/Library/Application Support on macOS.
func baseDir(goos string, getenv func(string) string) (string, error) {
	if goos == "windows" {
		if dir := getenv("AppData"); dir != "" {
			return dir, nil
		}
		return "", errors.New("cannot tell where the config file is: neither PORTHOLE_CONFIG nor AppData is set")
	}
	if dir := getenv("XDG_CONFIG_HOME"); dir != "" {
		if !filepath.IsAbs(dir) {
			return "", errors.New("XDG_CONFIG_HOME must be an absolute path")
		}
		return dir, nil
	}
	if home := getenv("HOME"); home != "" {
		return filepath.Join(home, ".config"), nil
	}
	return "", errors.New("cannot tell where the config file is: neither PORTHOLE_CONFIG nor HOME is set")
}

// ReadableByOthers reports whether the file's group or everyone may read it.
// It is always false on Windows, where Go cannot see who may read a file.
func ReadableByOthers(path string) bool {
	if runtime.GOOS == "windows" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o044 != 0
}
