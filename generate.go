// Package psync holds the repository-level code generation directive. The
// daemon and CLI live in cmd/psync, and everything else under internal/.
package psync

//go:generate go tool buf lint
//go:generate go tool buf generate
