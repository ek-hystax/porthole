package cli

import "runtime/debug"

// version returns the version Go recorded in the binary: the git tag, a
// version made from the commit when there is no tag, or "(devel)" when it was
// built without git information, as "go run" does.
func version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" {
		return "(unknown)"
	}
	return info.Main.Version
}
