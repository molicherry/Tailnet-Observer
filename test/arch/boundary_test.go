package arch_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const modulePrefix = "github.com/molicherry/Tailnet-Observer/"

type importRule struct {
	sourcePrefix     string
	forbiddenImports []string
	reason           string
}

var boundaryRules = []importRule{
	{
		sourcePrefix:     "pkg/protocol",
		forbiddenImports: []string{modulePrefix + "internal/", modulePrefix + "pkg/sdk"},
		reason:           "pkg/protocol must remain dependency-free from internal packages and pkg/sdk",
	},
	{
		sourcePrefix:     "pkg/sdk",
		forbiddenImports: []string{modulePrefix + "internal/"},
		reason:           "pkg/sdk must not import any internal package (PRD D04/D07/AGENTS.md)",
	},
	{
		sourcePrefix:     "internal/server",
		forbiddenImports: []string{modulePrefix + "internal/manager", modulePrefix + "internal/runner"},
		reason:           "internal/server must remain isolated from internal/manager and internal/runner (PRD D10/T52)",
	},
	{
		sourcePrefix:     "internal/manager",
		forbiddenImports: []string{modulePrefix + "internal/server"},
		reason:           "internal/manager must not import internal/server (PRD D10/T52)",
	},
	{
		sourcePrefix:     "internal/runner",
		forbiddenImports: []string{modulePrefix + "internal/server", modulePrefix + "internal/manager"},
		reason:           "internal/runner must not import internal/server or internal/manager (PRD D10/T48)",
	},
	{
		sourcePrefix:     "internal/diagnostics",
		forbiddenImports: []string{modulePrefix + "internal/manager", modulePrefix + "internal/runner"},
		reason:           "internal/diagnostics must not import internal/manager or internal/runner",
	},
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod from %s", dir)
		}
		dir = parent
	}
}

func matchPrefix(relPath, prefix string) bool {
	return relPath == prefix || strings.HasPrefix(relPath, prefix+"/")
}

func matchForbiddenImport(impPath, forbidden string) bool {
	if strings.HasSuffix(forbidden, "/") {
		return strings.HasPrefix(impPath, forbidden)
	}
	return impPath == forbidden || strings.HasPrefix(impPath, forbidden+"/")
}

func TestArchitecturalBoundariesAndTLSSafety(t *testing.T) {
	root := findRepoRoot(t)
	fset := token.NewFileSet()
	scanRoots := []string{"cmd", "pkg", "internal"}

	for _, sr := range scanRoots {
		scanDir := filepath.Join(root, sr)
		if _, err := os.Stat(scanDir); os.IsNotExist(err) {
			continue
		}

		err := filepath.WalkDir(scanDir, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
				return nil
			}

			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			relSlash := filepath.ToSlash(rel)

			fileAst, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
			if err != nil {
				t.Errorf("parse %s: %v", relSlash, err)
				return nil
			}

			for _, imp := range fileAst.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				for _, rule := range boundaryRules {
					if !matchPrefix(relSlash, rule.sourcePrefix) {
						continue
					}
					for _, forbidden := range rule.forbiddenImports {
						if matchForbiddenImport(impPath, forbidden) {
							t.Errorf("%s imports forbidden package %q (%s)", relSlash, impPath, rule.reason)
						}
					}
				}
			}

			if !strings.HasSuffix(d.Name(), "_test.go") {
				isPkgSDK := strings.HasPrefix(relSlash, "pkg/sdk/")
				ast.Inspect(fileAst, func(n ast.Node) bool {
					if ident, ok := n.(*ast.Ident); ok && ident.Name == "InsecureSkipVerify" {
						pos := fset.Position(ident.Pos())
						t.Errorf("%s:%d uses forbidden InsecureSkipVerify in production code (PRD D06/T54)", relSlash, pos.Line)
					}
					if isPkgSDK {
						if call, ok := n.(*ast.CallExpr); ok {
							if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Sys" {
								pos := fset.Position(call.Pos())
								t.Errorf("%s:%d calls forbidden .Sys() in pkg/sdk production code (use MagicSockObserver/MagicSockConnInjector; ADR-0001/ADR-0003)", relSlash, pos.Line)
							}
						}
					}
					return true
				})
			}

			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", scanDir, err)
		}
	}
}
