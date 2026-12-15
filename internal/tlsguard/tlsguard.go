// Copyright (c) 2026-Present Diagrid Inc.
// SPDX-License-Identifier: BUSL-1.1

// Package tlsguard finds changes that switch off Go's hybrid post-quantum TLS
// key exchange (X25519MLKEM768, SecP256r1MLKEM768, SecP384r1MLKEM1024).
//
// Go 1.24 and later offer the hybrid key exchange by default, so this repo
// gets it with no code. One line can turn it off without any other test
// noticing: an old go directive, the tlsmlkem or tlssecpmlkem GODEBUG setting,
// a CurvePreferences list without a hybrid curve, or a MaxVersion below TLS 1.3.
// The test in this package scans every tracked file for those.
package tlsguard

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Finding is one place that switches off the hybrid key exchange.
type Finding struct {
	Path string
	Line int
	Msg  string
}

func (f Finding) String() string {
	return fmt.Sprintf("%s:%d: %s", f.Path, f.Line, f.Msg)
}

const (
	minGoMinor = 24

	msgGoDirective  = "go directive %s is below 1.24, which does not offer the hybrid post-quantum key exchange by default; raise it to 1.24 or later"
	msgTLSMLKEM     = "GODEBUG %s=0 here switches off the hybrid post-quantum key exchange; remove the setting"
	msgCurvesNone   = "CurvePreferences names no hybrid post-quantum curve; add tls.X25519MLKEM768 (or tls.SecP256r1MLKEM768 / tls.SecP384r1MLKEM1024), or leave CurvePreferences unset"
	msgCurvesOpaque = "CurvePreferences is set from a value this check cannot read; write the list inline (for example []tls.CurveID{tls.X25519MLKEM768, tls.X25519}) so it can confirm a hybrid post-quantum curve is included"
	msgMaxVersion   = "MaxVersion caps TLS at 1.2 or older, which has no hybrid post-quantum key exchange; remove MaxVersion or set it to tls.VersionTLS13"
	msgParse        = "cannot parse this Go file, so its CurvePreferences and MaxVersion settings cannot be checked: %v"

	fieldCurvePreferences = "CurvePreferences"
	fieldMaxVersion       = "MaxVersion"

	// A MaxVersion number from versionSSL30 to versionTLS12 caps TLS where the
	// hybrid key exchange is not available. Numbers outside that range are not
	// TLS versions, so a MaxVersion field on an unrelated type is left alone.
	versionSSL30 = 0x0300
	versionTLS12 = 0x0303
)

// hybridCurves are the crypto/tls curve IDs that use a hybrid post-quantum
// key exchange.
var hybridCurves = map[string]bool{
	"X25519MLKEM768":     true,
	"SecP256r1MLKEM768":  true,
	"SecP384r1MLKEM1024": true,
}

// oldTLSVersions are the crypto/tls version constants for TLS 1.2 and older.
var oldTLSVersions = map[string]bool{
	"VersionSSL30": true,
	"VersionTLS10": true,
	"VersionTLS11": true,
	"VersionTLS12": true,
}

var (
	goDirectiveRE = regexp.MustCompile(`^\s*go\s+(\d+)\.(\d+)`)
	// tlsmlkem (Go 1.24) turns off X25519MLKEM768; tlssecpmlkem (Go 1.26)
	// turns off SecP256r1MLKEM768 and SecP384r1MLKEM1024.
	tlsmlkemRE   = regexp.MustCompile(`\b(tlsmlkem|tlssecpmlkem)\s*=\s*0\b`)
	goDebugRE    = regexp.MustCompile(`^\s*//go:debug\b`)
	dockerfileRE = regexp.MustCompile(`(?i)^(Dockerfile.*|.*\.dockerfile)$`)
)

var skipDirs = map[string]bool{"test": true, "tests": true, "testdata": true, "fixtures": true}

// Skip reports whether path is left out of the check: Go test files and
// anything under a test, tests, testdata or fixtures directory.
func Skip(path string) bool {
	path = filepath.ToSlash(path)
	if strings.HasSuffix(path, "_test.go") {
		return true
	}
	parts := strings.Split(path, "/")
	for _, dir := range parts[:len(parts)-1] {
		if skipDirs[dir] {
			return true
		}
	}
	return false
}

type kind int

const (
	kindNone kind = iota
	kindGoMod
	kindGo
	kindConfig // Dockerfile, YAML, shell
)

func kindOf(path string) kind {
	base := filepath.Base(path)
	switch {
	// go.work carries go and godebug directives too, and in workspace mode
	// its GODEBUG defaults replace the module's.
	case base == "go.mod", base == "go.work":
		return kindGoMod
	case strings.HasSuffix(base, ".go"):
		return kindGo
	case dockerfileRE.MatchString(base):
		return kindConfig
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".yaml", ".yml", ".sh", ".bash":
		return kindConfig
	}
	return kindNone
}

// CheckFile returns the findings in one file. path is used for the file type
// and in messages; content is the file's contents. It does not apply Skip.
func CheckFile(path string, content []byte) []Finding {
	k := kindOf(path)
	if k == kindNone {
		return nil
	}
	text := string(content)
	lines := strings.Split(text, "\n")
	var out []Finding
	add := func(line int, msg string) {
		out = append(out, Finding{Path: path, Line: line, Msg: msg})
	}

	for i, line := range lines {
		n := i + 1
		trimmed := strings.TrimSpace(line)
		switch k {
		case kindGoMod:
			if m := goDirectiveRE.FindStringSubmatch(line); m != nil {
				major, _ := strconv.Atoi(m[1])
				minor, _ := strconv.Atoi(m[2])
				if major < 1 || (major == 1 && minor < minGoMinor) {
					add(n, fmt.Sprintf(msgGoDirective, m[1]+"."+m[2]))
				}
			}
			// Covers `godebug tlsmlkem=0` and a line inside a godebug block.
			if !strings.HasPrefix(trimmed, "//") {
				if m := tlsmlkemRE.FindStringSubmatch(line); m != nil {
					add(n, fmt.Sprintf(msgTLSMLKEM, m[1]))
				}
			}
		case kindGo:
			if goDebugRE.MatchString(line) {
				if m := tlsmlkemRE.FindStringSubmatch(line); m != nil {
					add(n, fmt.Sprintf(msgTLSMLKEM, m[1]))
				}
			} else {
				for _, lit := range goStringLiterals(line) {
					if m := tlsmlkemRE.FindStringSubmatch(lit); m != nil {
						add(n, fmt.Sprintf(msgTLSMLKEM, m[1]))
						break
					}
				}
			}
		case kindConfig:
			if !strings.HasPrefix(trimmed, "#") {
				if m := tlsmlkemRE.FindStringSubmatch(line); m != nil {
					add(n, fmt.Sprintf(msgTLSMLKEM, m[1]))
				}
			}
		}
	}

	if k == kindGo {
		out = append(out, checkGoSource(path, content)...)
	}
	return out
}

// goStringLiterals returns the contents of the "..." and `...` literals on
// one line of Go source, stopping at a // comment so text after a string is
// not mistaken for part of it. A raw string that spans lines is not followed.
func goStringLiterals(line string) []string {
	var out []string
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case c == '/' && i+1 < len(line) && line[i+1] == '/':
			return out
		case c == '\'':
			// Skip a rune literal such as '"' so its quote does not open a string.
			for i++; i < len(line) && line[i] != '\''; i++ {
				if line[i] == '\\' {
					i++
				}
			}
		case c == '"' || c == '`':
			start := i + 1
			for i++; i < len(line) && line[i] != c; i++ {
				if c == '"' && line[i] == '\\' {
					i++
				}
			}
			out = append(out, line[start:min(i, len(line))])
		}
	}
	return out
}

// checkGoSource parses a Go file and checks every CurvePreferences and
// MaxVersion it sets, in a composite literal (CurvePreferences: ...) or by
// assignment (cfg.CurvePreferences = ...). Working on the syntax tree keeps
// comments out of the check and follows a value split across lines.
func checkGoSource(path string, content []byte) []Finding {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, content, parser.SkipObjectResolution)
	if err != nil {
		// Fail closed: a file the check cannot read could hide a setting.
		return []Finding{{Path: path, Line: parseErrorLine(err), Msg: fmt.Sprintf(msgParse, err)}}
	}
	var out []Finding
	check := func(field string, value ast.Expr) {
		var msg string
		switch field {
		case fieldCurvePreferences:
			msg = curvePreferencesProblem(value)
		case fieldMaxVersion:
			msg = maxVersionProblem(value)
		}
		if msg != "" {
			out = append(out, Finding{Path: path, Line: fset.Position(value.Pos()).Line, Msg: msg})
		}
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.KeyValueExpr:
			if key, ok := n.Key.(*ast.Ident); ok {
				check(key.Name, n.Value)
			}
		case *ast.AssignStmt:
			// A compound assignment (+=, |=) does not set a new value.
			if n.Tok != token.ASSIGN || len(n.Lhs) != len(n.Rhs) {
				return true
			}
			for i, lhs := range n.Lhs {
				if sel, ok := lhs.(*ast.SelectorExpr); ok {
					check(sel.Sel.Name, n.Rhs[i])
				}
			}
		}
		return true
	})
	return out
}

// parseErrorLine returns the line of the first parse error, or 1.
func parseErrorLine(err error) int {
	var list scanner.ErrorList
	if errors.As(err, &list) && len(list) > 0 {
		return list[0].Pos.Line
	}
	return 1
}

// curvePreferencesProblem returns the message for a CurvePreferences value,
// or "" when the value keeps a hybrid curve.
func curvePreferencesProblem(value ast.Expr) string {
	switch v := ast.Unparen(value).(type) {
	case *ast.Ident:
		if v.Name == "nil" {
			return "" // nil keeps Go's default, which includes the hybrid curves.
		}
	case *ast.CompositeLit:
		// An empty list also keeps Go's default.
		if len(v.Elts) == 0 || namesHybridCurve(v) {
			return ""
		}
		return msgCurvesNone
	case *ast.CallExpr:
		// The base slice of an append cannot be read, so the appended values
		// must name a hybrid curve.
		if fn, ok := v.Fun.(*ast.Ident); ok && fn.Name == "append" && namesHybridCurve(v) {
			return ""
		}
	}
	return msgCurvesOpaque
}

// namesHybridCurve reports whether an expression names a hybrid curve
// anywhere inside it.
func namesHybridCurve(expr ast.Node) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && hybridCurves[id.Name] {
			found = true
		}
		return !found
	})
	return found
}

// maxVersionProblem returns the message for a MaxVersion value, or "" when
// the value does not cap TLS at 1.2 or older.
func maxVersionProblem(value ast.Expr) string {
	value = ast.Unparen(value)
	if call, ok := value.(*ast.CallExpr); ok && len(call.Args) == 1 {
		if fn, ok := call.Fun.(*ast.Ident); ok && fn.Name == "uint16" {
			value = ast.Unparen(call.Args[0])
		}
	}
	switch v := value.(type) {
	case *ast.Ident:
		if oldTLSVersions[v.Name] {
			return msgMaxVersion
		}
	case *ast.SelectorExpr:
		if oldTLSVersions[v.Sel.Name] {
			return msgMaxVersion
		}
	case *ast.BasicLit:
		if v.Kind != token.INT {
			return ""
		}
		n, err := strconv.ParseUint(v.Value, 0, 64)
		if err == nil && n >= versionSSL30 && n <= versionTLS12 {
			return msgMaxVersion
		}
	}
	return ""
}

// ListFiles returns the repo-relative paths of the files to check under root:
// the git-tracked files, or every file outside .git when git is unavailable.
func ListFiles(root string) ([]string, error) {
	if _, err := exec.LookPath("git"); err == nil {
		cmd := exec.Command("git", "-C", root, "ls-files", "-z")
		if out, err := cmd.Output(); err == nil {
			var files []string
			for _, p := range bytes.Split(out, []byte{0}) {
				if len(p) > 0 {
					files = append(files, filepath.FromSlash(string(p)))
				}
			}
			return files, nil
		}
	}
	return walkFiles(root)
}

// walkFiles lists every file under root, skipping .git.
func walkFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("tlsguard: walk %s: %w", root, err)
	}
	return files, nil
}

// CheckRepo checks every listed file under root that Skip does not exclude.
func CheckRepo(root string) ([]Finding, error) {
	files, err := ListFiles(root)
	if err != nil {
		return nil, fmt.Errorf("tlsguard: list files: %w", err)
	}
	var out []Finding
	for _, rel := range files {
		if Skip(rel) || kindOf(rel) == kindNone {
			continue
		}
		content, err := os.ReadFile(filepath.Join(root, rel))
		if errors.Is(err, fs.ErrNotExist) {
			continue // tracked but deleted in the working tree
		}
		if err != nil {
			return nil, fmt.Errorf("tlsguard: read %s: %w", rel, err)
		}
		out = append(out, CheckFile(filepath.ToSlash(rel), content)...)
	}
	return out, nil
}
