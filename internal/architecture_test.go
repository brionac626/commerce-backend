package internal_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCoreModulesDoNotImportAdaptersOrPaymentSDK ensures core modules depend only on ports, not concrete adapters or payment-mock-service.
func TestCoreModulesDoNotImportAdaptersOrPaymentSDK(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.Walk("modules", func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, imp := range file.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			if strings.Contains(impPath, "/internal/adapters/") || strings.Contains(impPath, "github.com/brionac626/payment-mock-service") {
				t.Errorf("module file %s must depend on ports interfaces, not concrete package %s", path, impPath)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk modules: %v", err)
	}
}

// TestOrderModuleUsesCatalogPort ensures order module does not import catalog concrete package.
func TestOrderModuleUsesCatalogPort(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.Walk("modules/order", func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, imp := range file.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			if strings.HasSuffix(impPath, "/internal/modules/catalog") {
				t.Errorf("order module file %s must depend on ports.CatalogService, not concrete catalog package", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk modules/order: %v", err)
	}
}
