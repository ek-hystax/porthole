// Package parity compares what Porthole prints with what gh-pr-tools prints, to
// tell whether a ported command matches the old one. The live comparison is
// TestParity, behind the build tag "parity". Nothing else uses this package, and
// it can go when every command is ported.
package parity
