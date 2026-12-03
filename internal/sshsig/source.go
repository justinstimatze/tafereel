package sshsig

import "embed"

// Source is this package's own Go source, so a cache of what its checks
// decided can name the code that decided it.
//
//go:embed *.go
var Source embed.FS
