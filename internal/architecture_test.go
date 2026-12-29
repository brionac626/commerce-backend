package internal_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPaymentMockIsolation ensures payment-mock-service never imports commerce-core modules or coresql.
func TestPaymentMockIsolation(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.Walk("paymentmock", func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, imp := range file.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			if strings.Contains(impPath, "/internal/modules/") || strings.Contains(impPath, "/internal/db/coresql") {
				t.Errorf("paymentmock file %s must not import core package %s", path, impPath)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk paymentmock: %v", err)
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
