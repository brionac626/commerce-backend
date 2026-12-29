package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// BrandConfig holds single-tenant store settings loaded from brand.yaml and env overrides.
type BrandConfig struct {
	Name              string `yaml:"name"`
	Slug              string `yaml:"slug"`
	DefaultCurrency   string `yaml:"defaultCurrency"`
	LowStockThreshold int32  `yaml:"lowStockThreshold"`
	PaymentTTLMinutes int    `yaml:"paymentTTLMinutes"`
	DefaultReturnURL  string `yaml:"defaultReturnUrl"`
}

type brandFile struct {
	Brand BrandConfig `yaml:"brand"`
}

// DefaultBrandConfig returns safe defaults for local development.
func DefaultBrandConfig() BrandConfig {
	return BrandConfig{
		Name:              "Atelier Nord",
		Slug:              "atelier-nord",
		DefaultCurrency:   "TWD",
		LowStockThreshold: 5,
		PaymentTTLMinutes: 15,
		DefaultReturnURL:  "http://localhost:3000/checkout/result",
	}
}

// LoadBrandConfig loads brand.yaml when present and applies environment variable overrides.
func LoadBrandConfig(path string) (BrandConfig, error) {
	cfg := DefaultBrandConfig()

	if path == "" {
		path = envString("BRAND_CONFIG_PATH", "brand.yaml")
	}

	if data, err := os.ReadFile(path); err == nil {
		var parsed brandFile
		if err := yaml.Unmarshal(data, &parsed); err != nil {
			return BrandConfig{}, fmt.Errorf("parse brand config %s: %w", path, err)
		}
		if parsed.Brand.Name != "" {
			cfg.Name = parsed.Brand.Name
		}
		if parsed.Brand.Slug != "" {
			cfg.Slug = parsed.Brand.Slug
		}
		if parsed.Brand.DefaultCurrency != "" {
			cfg.DefaultCurrency = strings.ToUpper(parsed.Brand.DefaultCurrency)
		}
		if parsed.Brand.LowStockThreshold > 0 {
			cfg.LowStockThreshold = parsed.Brand.LowStockThreshold
		}
		if parsed.Brand.PaymentTTLMinutes > 0 {
			cfg.PaymentTTLMinutes = parsed.Brand.PaymentTTLMinutes
		}
		if parsed.Brand.DefaultReturnURL != "" {
			cfg.DefaultReturnURL = parsed.Brand.DefaultReturnURL
		}
	} else if !os.IsNotExist(err) {
		return BrandConfig{}, fmt.Errorf("read brand config %s: %w", path, err)
	}

	if v := os.Getenv("BRAND_NAME"); v != "" {
		cfg.Name = v
	}
	if v := os.Getenv("BRAND_CURRENCY"); v != "" {
		cfg.DefaultCurrency = strings.ToUpper(v)
	}
	if v := os.Getenv("BRAND_LOW_STOCK_THRESHOLD"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return BrandConfig{}, fmt.Errorf("invalid BRAND_LOW_STOCK_THRESHOLD %q", v)
		}
		cfg.LowStockThreshold = int32(n)
	}
	if v := os.Getenv("BRAND_DEFAULT_RETURN_URL"); v != "" {
		cfg.DefaultReturnURL = v
	}

	return cfg, nil
}

// CoreConfig configures the commerce-core service (:8080).
type CoreConfig struct {
	Port                  string
	DatabaseURL           string
	RedisURL              string
	S3Endpoint            string
	S3PublicURL           string
	S3Bucket              string
	S3AccessKey           string
	S3SecretKey           string
	S3UseSSL              bool
	S3Region              string
	JWTSecret             string
	AccessTokenTTL        time.Duration
	RefreshTokenTTL       time.Duration
	PaymentProvider       string
	PaymentMockBaseURL    string
	PaymentMockPublicURL  string
	PaymentMerchantAPIKey string
	PaymentWebhookSecret  string
	CoreWebhookURL        string
	WebhookMaxSkew        time.Duration
	CORSAllowedOrigins    []string
	ExpirySweepInterval   time.Duration
	OutboxPollInterval    time.Duration
	Brand                 BrandConfig
	ServiceVersion        string
}

// LoadCoreConfig reads CoreConfig from environment variables with local dev defaults.
func LoadCoreConfig() (CoreConfig, error) {
	brand, err := LoadBrandConfig("")
	if err != nil {
		return CoreConfig{}, err
	}

	return CoreConfig{
		Port:                  envString("PORT", "8080"),
		DatabaseURL:           envString("DATABASE_URL", "postgres://commerce:commerce_dev_password@localhost:5432/commerce_core?sslmode=disable"),
		RedisURL:              envString("REDIS_URL", "redis://localhost:6379/0"),
		S3Endpoint:            envString("S3_ENDPOINT", "http://localhost:9000"),
		S3PublicURL:           envString("S3_PUBLIC_URL", "http://localhost:9000"),
		S3Bucket:              envString("S3_BUCKET", "commerce-media"),
		S3AccessKey:           envString("S3_ACCESS_KEY", "minioadmin"),
		S3SecretKey:           envString("S3_SECRET_KEY", "minioadmin_dev_password"),
		S3UseSSL:              envBool("S3_USE_SSL", false),
		S3Region:              envString("S3_REGION", "us-east-1"),
		JWTSecret:             envString("JWT_SECRET", "dev-only-change-me-jwt-secret-min-32-chars"),
		AccessTokenTTL:        envDuration("ACCESS_TOKEN_TTL", 15*time.Minute),
		RefreshTokenTTL:       envDuration("REFRESH_TOKEN_TTL", 7*24*time.Hour),
		PaymentProvider:       envString("PAYMENT_PROVIDER", "mock"),
		PaymentMockBaseURL:    strings.TrimRight(envString("PAYMENT_MOCK_BASE_URL", "http://localhost:8081"), "/"),
		PaymentMockPublicURL:  strings.TrimRight(envString("PAYMENT_MOCK_PUBLIC_URL", "http://localhost:8081"), "/"),
		PaymentMerchantAPIKey: envString("PAYMENT_MERCHANT_API_KEY", "dev-merchant-api-key"),
		PaymentWebhookSecret:  envString("PAYMENT_WEBHOOK_SECRET", "dev-webhook-hmac-secret"),
		CoreWebhookURL:        envString("CORE_WEBHOOK_URL", "http://localhost:8080/api/v1/webhooks/payment"),
		WebhookMaxSkew:        envDuration("WEBHOOK_MAX_SKEW", 5*time.Minute),
		CORSAllowedOrigins:    envCSV("CORS_ALLOWED_ORIGINS", []string{"http://localhost:3000", "http://localhost:5173"}),
		ExpirySweepInterval:   envDuration("ORDER_EXPIRY_SWEEP_INTERVAL", 30*time.Second),
		OutboxPollInterval:    envDuration("OUTBOX_POLL_INTERVAL", 5*time.Second),
		Brand:                 brand,
		ServiceVersion:        envString("SERVICE_VERSION", "0.1.0"),
	}, nil
}

// PaymentMockConfig configures the independent payment-mock-service (:8081).
type PaymentMockConfig struct {
	Port               string
	DatabaseURL        string
	PublicBaseURL      string
	MerchantAPIKey     string
	WebhookSecret      string
	RetryDelays        []time.Duration
	CORSAllowedOrigins []string
	ServiceVersion     string
}

// LoadPaymentMockConfig reads PaymentMockConfig from environment variables.
func LoadPaymentMockConfig() PaymentMockConfig {
	return PaymentMockConfig{
		Port:               envString("PORT", "8081"),
		DatabaseURL:        envString("DATABASE_URL", "postgres://commerce:commerce_dev_password@localhost:5432/payment_mock?sslmode=disable"),
		PublicBaseURL:      strings.TrimRight(envString("PUBLIC_BASE_URL", "http://localhost:8081"), "/"),
		MerchantAPIKey:     envString("MERCHANT_API_KEY", "dev-merchant-api-key"),
		WebhookSecret:      envString("WEBHOOK_SECRET", "dev-webhook-hmac-secret"),
		RetryDelays:        []time.Duration{1 * time.Second, 5 * time.Second, 30 * time.Second, 2 * time.Minute},
		CORSAllowedOrigins: envCSV("CORS_ALLOWED_ORIGINS", []string{"http://localhost:3000", "http://localhost:5173"}),
		ServiceVersion:     envString("SERVICE_VERSION", "0.1.0"),
	}
}

func envString(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return parsed
}

func envDuration(key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}

func envCSV(key string, fallback []string) []string {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return fallback
	}
	return out
}
