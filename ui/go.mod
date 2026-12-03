// This file exists so that the Go toolchain prunes the ui/ directory
// from the root module's package patterns.
//
// ui/node_modules contains third-party packages, one of which ships a
// stray Go package. Without this go.mod, `go build ./...` and `go test ./...`
// would descend into node_modules and try to build it.
//
// The ui/ tree is JavaScript and TypeScript; it has no Go code, and its
// dependencies are managed by npm.
module github.com/tlmcguire/aisai/ui

go 1.25
