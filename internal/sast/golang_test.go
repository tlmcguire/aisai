package sast

import (
	"testing"

	"github.com/tlmcguire/aisai/internal/ast"
)

// Go modules are scanned with the pattern rules of the polyglot engine (the
// Go entries in pgGo) and the same engine as every other language. A Go
// module from the registry is therefore checked by these rules, which is the
// decision recorded for W16 in docs/plan/decisions.md.
func TestGoModuleRulesFire(t *testing.T) {
	engine := NewEngine()

	bad := `package client

import "crypto/tls"

func New() *tls.Config {
	return &tls.Config{InsecureSkipVerify: true}
}
`
	f, err := ast.ParseString("example.com/fixture@v1.0.0/client.go", bad)
	if err != nil {
		t.Fatal(err)
	}
	var hit bool
	for _, fin := range engine.Scan([]*ast.File{f}) {
		if fin.Rule == RuleTLSVerifyDisabled {
			hit = true
		}
	}
	if !hit {
		t.Errorf("TLS verification disabled in a Go module was not reported")
	}

	// The fixture the audit tests use is clean and must stay clean.
	clean := `package fixture

// Hello returns a fixed greeting.
func Hello() string { return "hello" }
`
	g, err := ast.ParseString("example.com/fixture@v1.0.0/main.go", clean)
	if err != nil {
		t.Fatal(err)
	}
	if got := engine.Scan([]*ast.File{g}); len(got) != 0 {
		t.Errorf("clean Go fixture produced %d findings: %v", len(got), got[0].Rule)
	}
}
