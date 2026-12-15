// Copyright (c) 2026-Present Diagrid Inc.
// SPDX-License-Identifier: BUSL-1.1

package tlsguard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRepoKeepsHybridKeyExchange fails CI when any tracked file in any module
// of this repo switches off Go's hybrid post-quantum key exchange.
func TestRepoKeepsHybridKeyExchange(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repo root not found at %s: %v", root, err)
	}
	findings, err := CheckRepo(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range findings {
		t.Error(f.String())
	}
}

// goSrc wraps body in a Go file that parses, as the body of a function with
// a *tls.Config, a []tls.CurveID and a uint16 in scope.
func goSrc(body string) string {
	return "package p\n\nimport \"crypto/tls\"\n\nfunc f(cfg *tls.Config, curves []tls.CurveID, v uint16) {\n" + body + "\n}\n"
}

func TestCheckFile(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		content string
		want    string // substring of the message; "" means no finding
	}{
		// go directive
		{"go directive 1.24 passes", "go.mod", "module x\n\ngo 1.24\n", ""},
		{"go directive 1.26.4 passes", "examples/a/go.mod", "module x\n\ngo 1.26.4\n", ""},
		{"go directive 1.23 fails", "adapters/a/go.mod", "module x\n\ngo 1.23.4\n", "raise it to 1.24"},
		{"go directive 1.9 fails", "go.mod", "module x\ngo 1.9\n", "raise it to 1.24"},

		// tlsmlkem
		{"go.mod godebug other passes", "go.mod", "go 1.26\ngodebug tlsrsakex=1\n", ""},
		{"go.mod godebug line fails", "go.mod", "go 1.26\ngodebug tlsmlkem=0\n", "remove the setting"},
		{"go.work godebug line fails", "go.work", "go 1.26\ngodebug tlsmlkem=0\n", "remove the setting"},
		{"go.work go directive 1.23 fails", "go.work", "go 1.23\nuse .\n", "raise it to 1.24"},
		{"go.mod tlssecpmlkem fails", "go.mod", "go 1.26\ngodebug tlssecpmlkem=0\n", "tlssecpmlkem=0"},
		{"go:debug tlssecpmlkem fails", "main.go", "//go:debug tlssecpmlkem=0\npackage main\n", "tlssecpmlkem=0"},
		{"yaml tlssecpmlkem fails", "deploy.yaml", "value: tlssecpmlkem=0\n", "tlssecpmlkem=0"},
		{"go.mod godebug block fails", "go.mod", "go 1.26\ngodebug (\n\ttlsmlkem=0\n)\n", "remove the setting"},
		{"go:debug other passes", "main.go", "//go:debug tlsrsakex=1\npackage main\n", ""},
		{"go:debug fails", "main.go", "//go:debug tlsmlkem=0\npackage main\n", "remove the setting"},
		{"go string fails", "main.go", "package main\nvar s = \"GODEBUG=tlsmlkem=0\"\n", "remove the setting"},
		{"go raw string fails", "main.go", "package main\nvar s = `tlsmlkem=0`\n", "remove the setting"},
		{"go comment passes", "main.go", "package main\n// never set tlsmlkem=0\n", ""},
		{"go string then comment passes", "main.go", "package main\nvar x = \"a\" // never set tlsmlkem=0\n", ""},
		{"go rune quote then comment passes", "main.go", "package main\nvar r = '\"' // never set tlsmlkem=0\n", ""},
		{"go second string fails", "main.go", goSrc("f(\"a\", \"GODEBUG=tlsmlkem=0\")"), "tlsmlkem=0"},
		{"go escaped quote string fails", "main.go", "package main\nvar s = \"\\\"x\\\" tlsmlkem=0\"\n", "tlsmlkem=0"},
		{"go string tlsmlkem=1 passes", "main.go", "package main\nvar s = \"tlsmlkem=1\"\n", ""},
		{"Dockerfile passes", "Dockerfile", "FROM scratch\nENV GODEBUG=tlsrsakex=1\n", ""},
		{"Dockerfile fails", "build/Dockerfile.agent", "FROM scratch\nENV GODEBUG=tlsmlkem=0\n", "remove the setting"},
		{"dockerfile suffix fails", "agent.dockerfile", "ENV GODEBUG=tlsmlkem=0\n", "remove the setting"},
		{"yaml passes", "deploy.yaml", "env:\n- name: GODEBUG\n  value: tlsrsakex=1\n", ""},
		{"yaml fails", "deploy.yml", "env:\n- name: GODEBUG\n  value: tlsmlkem=0\n", "remove the setting"},
		{"shell passes", "run.sh", "export GODEBUG=x509sha1=1\n", ""},
		{"shell fails", "run.sh", "export GODEBUG=tlsmlkem=0\n", "remove the setting"},
		{"unknown type ignored", "notes.txt", "tlsmlkem=0\n", ""},

		// CurvePreferences
		{"curves inline hybrid passes", "c.go", goSrc("c := &tls.Config{\n\tCurvePreferences: []tls.CurveID{\n\t\ttls.X25519MLKEM768,\n\t\ttls.X25519,\n\t},\n}\n"), ""},
		{"curves SecP256r1MLKEM768 passes", "c.go", goSrc("cfg.CurvePreferences = []tls.CurveID{tls.SecP256r1MLKEM768}\n"), ""},
		{"curves SecP384r1MLKEM1024 passes", "c.go", goSrc("cfg.CurvePreferences = []tls.CurveID{tls.SecP384r1MLKEM1024}\n"), ""},
		{"curves append hybrid passes", "c.go", goSrc("cfg.CurvePreferences = append(curves, tls.X25519MLKEM768)\n"), ""},
		{"curves nil passes", "c.go", goSrc("cfg.CurvePreferences = nil\n"), ""},
		{"curves comparison passes", "c.go", goSrc("if cfg.CurvePreferences == nil {}\n"), ""},
		{"curves inline classical fails", "c.go", goSrc("c := &tls.Config{\n\tCurvePreferences: []tls.CurveID{\n\t\ttls.X25519,\n\t\ttls.CurveP256,\n\t},\n}\n"), "names no hybrid"},
		{"curves variable fails", "c.go", goSrc("c := &tls.Config{CurvePreferences: curves}\n"), "write the list inline"},
		{"curves call fails", "c.go", goSrc("cfg.CurvePreferences = defaultCurves()\n"), "write the list inline"},
		{"curves append classical fails", "c.go", goSrc("cfg.CurvePreferences = append(curves, tls.X25519)\n"), "write the list inline"},
		{"curves empty literal passes", "c.go", goSrc("_ = &tls.Config{CurvePreferences: []tls.CurveID{}}"), ""},
		{"curves empty assignment passes", "c.go", goSrc("cfg.CurvePreferences = []tls.CurveID{}"), ""},
		{"curves hybrid only in comment fails", "c.go", goSrc("_ = &tls.Config{\n\tCurvePreferences: []tls.CurveID{\n\t\t// tls.X25519MLKEM768,\n\t\ttls.X25519,\n\t},\n}"), "names no hybrid"},
		{"curves hybrid only in block comment fails", "c.go", goSrc("cfg.CurvePreferences = []tls.CurveID{tls.X25519 /* tls.X25519MLKEM768 */}"), "names no hybrid"},
		{"curves hybrid only in trailing comment fails", "c.go", goSrc("cfg.CurvePreferences = []tls.CurveID{tls.X25519} // tls.X25519MLKEM768"), "names no hybrid"},
		{"curves append hybrid only in comment fails", "c.go", goSrc("cfg.CurvePreferences = append(curves, tls.X25519) // tls.X25519MLKEM768"), "write the list inline"},
		{"curves hybrid beside comment passes", "c.go", goSrc("cfg.CurvePreferences = []tls.CurveID{\n\t// keep the hybrid curve first\n\ttls.X25519MLKEM768,\n}"), ""},
		{"curves commented-out setting passes", "c.go", goSrc("// cfg.CurvePreferences = []tls.CurveID{tls.X25519}"), ""},

		// MaxVersion
		{"max TLS 1.3 passes", "m.go", goSrc("c := &tls.Config{MaxVersion: tls.VersionTLS13}\n"), ""},
		{"max 0x0304 passes", "m.go", goSrc("cfg.MaxVersion = 0x0304\n"), ""},
		{"max TLS 1.2 fails", "m.go", goSrc("c := &tls.Config{MaxVersion: tls.VersionTLS12}\n"), "tls.VersionTLS13"},
		{"max TLS 1.0 fails", "m.go", goSrc("cfg.MaxVersion = tls.VersionTLS10\n"), "tls.VersionTLS13"},
		{"max hex fails", "m.go", goSrc("c := &tls.Config{MaxVersion: 0x0303}\n"), "tls.VersionTLS13"},
		{"max uint16 hex fails", "m.go", goSrc("cfg.MaxVersion = uint16(0x0303)\n"), "tls.VersionTLS13"},
		{"max uint16 const fails", "m.go", goSrc("cfg.MaxVersion = uint16(tls.VersionTLS11)\n"), "tls.VersionTLS13"},
		{"max decimal fails", "m.go", goSrc("cfg.MaxVersion = 771\n"), "tls.VersionTLS13"},
		{"max SSL3 fails", "m.go", goSrc("cfg.MaxVersion = tls.VersionSSL30\n"), "tls.VersionTLS13"},
		{"max TLS 1.2 across lines fails", "m.go", goSrc("_ = &tls.Config{\n\tMaxVersion:\n\t\ttls.VersionTLS12,\n}"), "tls.VersionTLS13"},
		{"max TLS 1.2 assignment across lines fails", "m.go", goSrc("cfg.MaxVersion =\n\ttls.VersionTLS12"), "tls.VersionTLS13"},
		{"max TLS 1.2 in line comment passes", "m.go", goSrc("_ = &tls.Config{\n\t// MaxVersion: tls.VersionTLS12,\n\tMaxVersion: tls.VersionTLS13,\n}"), ""},
		{"max TLS 1.2 in block comment passes", "m.go", goSrc("/* cfg.MaxVersion = tls.VersionTLS12 */"), ""},
		{"max zero passes", "m.go", goSrc("cfg.MaxVersion = 0"), ""},
		{"max variable passes", "m.go", goSrc("cfg.MaxVersion = v"), ""},
		{"max small non-TLS number passes", "m.go", "package p\n\ntype retry struct{ MaxVersion int }\n\nvar r = retry{MaxVersion: 2}\n", ""},
		{"max compound assignment passes", "m.go", "package p\n\ntype s struct{ MaxVersion int }\n\nfunc f(c *s) { c.MaxVersion += 1 }\n", ""},

		// Go files that do not parse
		{"unparsable go file fails", "bad.go", "package main\nfunc {\n", "cannot parse"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CheckFile(tt.path, []byte(tt.content))
			if tt.want == "" {
				if len(got) != 0 {
					t.Fatalf("want no findings, got %v", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("want 1 finding, got %v", got)
			}
			if !strings.Contains(got[0].Msg, tt.want) {
				t.Errorf("message %q does not contain %q", got[0].Msg, tt.want)
			}
			if got[0].Path != tt.path {
				t.Errorf("path = %q, want %q", got[0].Path, tt.path)
			}
		})
	}
}

func TestCheckFileLineNumbers(t *testing.T) {
	content := "package x\n\nvar c = &tls.Config{\n\tMinVersion: tls.VersionTLS12,\n\tMaxVersion: tls.VersionTLS12,\n\tCurvePreferences: []tls.CurveID{\n\t\ttls.CurveP256,\n\t},\n}\n"
	got := CheckFile("x.go", []byte(content))
	if len(got) != 2 {
		t.Fatalf("want 2 findings, got %v", got)
	}
	lines := map[int]bool{got[0].Line: true, got[1].Line: true}
	if !lines[5] || !lines[6] {
		t.Errorf("want findings on lines 5 and 6, got %v", got)
	}
	if s := got[0].String(); !strings.HasPrefix(s, "x.go:") {
		t.Errorf("String() = %q, want file:line prefix", s)
	}
}

func TestSkip(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"runner.go", false},
		{"adapters/eino/adapter.go", false},
		{"go.mod", false},
		{"runner_test.go", true},
		{"test/tls.go", true},
		{"a/tests/Dockerfile", true},
		{"a/testdata/go.mod", true},
		{"a/fixtures/deploy.yaml", true},
		{"a/testing/tls.go", false},
	}
	for _, tt := range tests {
		if got := Skip(tt.path); got != tt.want {
			t.Errorf("Skip(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

func TestWalkFilesSkipsGitDir(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{".git/config", "go.mod", "sub/Dockerfile"} {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := walkFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(files, ",")
	want := strings.Join([]string{"go.mod", filepath.FromSlash("sub/Dockerfile")}, ",")
	if got != want {
		t.Errorf("walkFiles = %q, want %q", got, want)
	}
}

func TestListFilesIncludesNestedModules(t *testing.T) {
	files, err := ListFiles(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, f := range files {
		found[filepath.ToSlash(f)] = true
	}
	for _, want := range []string{"go.mod", "adapters/eino/go.mod", "examples/mcp/go.mod"} {
		if !found[want] {
			t.Errorf("ListFiles missed %s", want)
		}
	}
}
