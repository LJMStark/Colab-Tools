package colab

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestEngineEmbeddedPythonSyntax compiles every Python snippet embedded in engine.go,
// including fmt.Sprintf templates (checking %% escaping and placeholder syntax).
func TestEngineEmbeddedPythonSyntax(t *testing.T) {
	pyPath, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "engine.go", nil, 0)
	if err != nil {
		t.Fatalf("parse engine.go: %v", err)
	}

	type snippet struct {
		line int
		code string
	}
	var snippets []snippet

	fmtVerbRe := regexp.MustCompile(`%[%#+ 0-9.*-]*[a-zA-Z]`)
	substituteFmt := func(tmpl string) (string, error) {
		var badVerb string
		rendered := fmtVerbRe.ReplaceAllStringFunc(tmpl, func(m string) string {
			if m == "%%" {
				return "%"
			}
			verb := m[len(m)-1]
			switch verb {
			case 'd', 'v', 'x', 'X', 'o', 'f', 'g':
				return "1"
			case 's', 'q':
				return "'placeholder'"
			case 't':
				return "True"
			default:
				badVerb = m
				return m
			}
		})
		if badVerb != "" {
			return "", fmt.Errorf("unexpected fmt verb %q (forgot to escape literal %% as %%%%?)", badVerb)
		}
		return rendered, nil
	}

	isPythonLiteral := func(s string) bool {
		trimmed := strings.TrimSpace(s)
		return strings.HasPrefix(trimmed, "import ") && strings.Contains(trimmed, "\n")
	}

	seenPos := map[token.Pos]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "fmt" && sel.Sel.Name == "Sprintf" && len(call.Args) >= 1 {
					if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						raw, err := strconv.Unquote(lit.Value)
						if err == nil && isPythonLiteral(raw) {
							seenPos[lit.Pos()] = true
							rendered, err := substituteFmt(raw)
							line := fset.Position(lit.Pos()).Line
							if err != nil {
								t.Errorf("engine.go:%d: %v", line, err)
								return true
							}
							// Handle already-quoted '%s' -> ''placeholder'' or "%s" -> "'placeholder'"
							rendered = strings.ReplaceAll(rendered, "''placeholder''", "'placeholder'")
							snippets = append(snippets, snippet{line: line, code: rendered})
						}
					}
				}
			}
			return true
		}
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING || seenPos[lit.Pos()] {
			return true
		}
		raw, err := strconv.Unquote(lit.Value)
		if err == nil && isPythonLiteral(raw) {
			snippets = append(snippets, snippet{
				line: fset.Position(lit.Pos()).Line,
				code: raw,
			})
		}
		return true
	})

	if len(snippets) < 6 {
		t.Fatalf("expected >=6 embedded Python snippets in engine.go, found %d", len(snippets))
	}

	tmpDir := t.TempDir()
	for i, sn := range snippets {
		p := filepath.Join(tmpDir, fmt.Sprintf("snippet_%d_line_%d.py", i, sn.line))
		if err := os.WriteFile(p, []byte(sn.code), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(pyPath, "-m", "py_compile", p)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("engine.go:%d embedded Python failed py_compile: %v\n%s", sn.line, err, out)
		}
	}
}
