// Package review holds the pull request, review, thread, CI check and ticket
// types and every rule about them. It makes no network calls and reads no files
// or environment. Two depguard rules in .golangci.yml guard this. The package
// may import only a short list of standard packages, and its tests may read
// files but may not import the network packages or a service package. The rules
// see direct imports only.
package review
