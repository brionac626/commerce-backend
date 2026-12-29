package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadBrandConfigAndEnvOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "brand.yaml")
	content := []byte(`
brand:
  name: "Kuro Goods"
  slug: "kuro-goods"
  defaultCurrency: "jpy"
  lowStockThreshold: 3
  paymentTTLMinutes: 20
  defaultReturnUrl: "https://kuro.example/result"
`)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write temp brand.yaml: %v", err)
	}

	t.Setenv("BRAND_NAME", "Kuro Studio")
	t.Setenv("BRAND_LOW_STOCK_THRESHOLD", "7")

	cfg, err := LoadBrandConfig(path)
	if err != nil {
		t.Fatalf("LoadBrandConfig error: %v", err)
	}
	if cfg.Name != "Kuro Studio" {
		t.Fatalf("expected env override name Kuro Studio, got %q", cfg.Name)
	}
	if cfg.DefaultCurrency != "JPY" {
		t.Fatalf("expected uppercased JPY, got %q", cfg.DefaultCurrency)
	}
	if cfg.LowStockThreshold != 7 {
		t.Fatalf("expected env override threshold 7, got %d", cfg.LowStockThreshold)
	}
	if cfg.PaymentTTLMinutes != 20 {
		t.Fatalf("expected paymentTTLMinutes 20, got %d", cfg.PaymentTTLMinutes)
	}
	if cfg.DefaultReturnURL != "https://kuro.example/result" {
		t.Fatalf("unexpected defaultReturnUrl %q", cfg.DefaultReturnURL)
	}
}
