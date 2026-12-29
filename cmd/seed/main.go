package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/brionac626/commerce-backend/db"
	"github.com/brionac626/commerce-backend/internal/config"
	"github.com/brionac626/commerce-backend/internal/db/coresql"
	"github.com/brionac626/commerce-backend/internal/platform"
)

type seedSku struct {
	Code       string
	Attributes map[string]string
	PriceMinor int64
	StockQty   int32
}

type seedProduct struct {
	CategorySlug string
	Slug         string
	Title        string
	Description  string
	Skus         []seedSku
}

func main() {
	logger := platform.NewLogger("commerce-seed")

	cfg, err := config.LoadCoreConfig()
	if err != nil {
		logger.Error("load config failed", "error", err)
		os.Exit(1)
	}

	ctx := context.Background()
	pool, err := platform.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("connect postgres failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	if err := db.MigrateCommerceCore(ctx, pool); err != nil {
		logger.Error("migrate commerce_core failed", "error", err)
		os.Exit(1)
	}

	if err := RunSeed(ctx, pool, cfg.Brand.DefaultCurrency); err != nil {
		logger.Error("seed failed", "error", err)
		os.Exit(1)
	}
	logger.Info("seed completed idempotently", "brand", cfg.Brand.Name, "currency", cfg.Brand.DefaultCurrency)
}

// RunSeed idempotently creates default admin/customer accounts, 3 categories, and 5 multi-SKU products.
func RunSeed(ctx context.Context, pool *pgxpool.Pool, currency string) error {
	if currency == "" {
		currency = "TWD"
	}
	currency = strings.ToUpper(currency)

	if err := ensureUser(ctx, pool, "admin@commerce.local", "Admin1234!", "Store Admin", "admin"); err != nil {
		return fmt.Errorf("seed admin user: %w", err)
	}
	if err := ensureUser(ctx, pool, "customer@commerce.local", "Customer1234!", "Demo Customer", "customer"); err != nil {
		return fmt.Errorf("seed customer user: %w", err)
	}

	categories := []struct {
		slug      string
		name      string
		sortOrder int32
	}{
		{"apparel", "質感服飾", 1},
		{"accessories", "日常配件", 2},
		{"home-living", "居家選物", 3},
	}

	q := coresql.New(pool)
	catIDs := make(map[string]uuid.UUID, len(categories))
	for _, cat := range categories {
		existing, err := q.GetCategoryBySlug(ctx, cat.slug)
		if err == nil {
			catIDs[cat.slug] = existing.ID
			continue
		}
		created, err := q.CreateCategory(ctx, coresql.CreateCategoryParams{
			ID:        platform.NewUUIDv7(),
			Slug:      cat.slug,
			Name:      cat.name,
			SortOrder: cat.sortOrder,
			IsActive:  true,
		})
		if err != nil {
			return fmt.Errorf("seed category %s: %w", cat.slug, err)
		}
		catIDs[cat.slug] = created.ID
	}

	products := []seedProduct{
		{
			CategorySlug: "apparel",
			Slug:         "heavyweight-organic-tee",
			Title:        "重磅有機棉短袖上衣",
			Description:  "280g 精梳有機棉，挺闊剪裁久洗不變形，適合四季日常單穿與內搭。",
			Skus: []seedSku{
				{Code: "TEE-BLK-M", Attributes: map[string]string{"color": "曜石黑", "size": "M"}, PriceMinor: 1280, StockQty: 25},
				{Code: "TEE-BLK-L", Attributes: map[string]string{"color": "曜石黑", "size": "L"}, PriceMinor: 1280, StockQty: 18},
				{Code: "TEE-WHT-M", Attributes: map[string]string{"color": "米白", "size": "M"}, PriceMinor: 1280, StockQty: 4},
			},
		},
		{
			CategorySlug: "apparel",
			Slug:         "merino-knit-cardigan",
			Title:        "美麗諾羊毛針織開衫",
			Description:  "透氣親膚細針織法，輕鬆應對冷氣房與換季溫差。",
			Skus: []seedSku{
				{Code: "CRD-NVY-M", Attributes: map[string]string{"color": "海藍", "size": "M"}, PriceMinor: 2980, StockQty: 12},
				{Code: "CRD-OAT-L", Attributes: map[string]string{"color": "燕麥", "size": "L"}, PriceMinor: 2980, StockQty: 3},
			},
		},
		{
			CategorySlug: "accessories",
			Slug:         "canvas-commuter-tote",
			Title:        "防潑水厚磅帆布托特包",
			Description:  "16oz 蠟感帆布可收納 15 吋筆電，內附獨立水壺袋與拉鍊暗袋。",
			Skus: []seedSku{
				{Code: "BAG-KHK-OS", Attributes: map[string]string{"color": "卡其", "size": "ONE SIZE"}, PriceMinor: 1850, StockQty: 20},
				{Code: "BAG-CHR-OS", Attributes: map[string]string{"color": "炭灰", "size": "ONE SIZE"}, PriceMinor: 1850, StockQty: 15},
			},
		},
		{
			CategorySlug: "accessories",
			Slug:         "minimal-leather-cardholder",
			Title:        "植鞣牛皮極簡卡夾",
			Description:  "手工邊緣磨光工藝，可容納 6 張卡片與對折鈔票，隨時間養成溫潤光澤。",
			Skus: []seedSku{
				{Code: "CRD-TAN-OS", Attributes: map[string]string{"color": "琥珀棕", "size": "ONE SIZE"}, PriceMinor: 1450, StockQty: 2},
				{Code: "CRD-BLK-OS", Attributes: map[string]string{"color": "深黑", "size": "ONE SIZE"}, PriceMinor: 1450, StockQty: 14},
			},
		},
		{
			CategorySlug: "home-living",
			Slug:         "stoneware-pour-over-mug",
			Title:        "霧面炻器手沖馬克杯",
			Description:  "台灣陶藝工作室小量窯燒，320ml 容量搭配微收口杯緣留住咖啡香氣。",
			Skus: []seedSku{
				{Code: "MUG-SLG-320", Attributes: map[string]string{"color": "青灰釉", "capacity": "320ml"}, PriceMinor: 880, StockQty: 30},
				{Code: "MUG-SND-320", Attributes: map[string]string{"color": "砂岩米", "capacity": "320ml"}, PriceMinor: 880, StockQty: 22},
			},
		},
	}

	emptyImages := []byte(`[]`)
	for _, p := range products {
		existing, err := q.GetProductBySlug(ctx, p.Slug)
		var productID uuid.UUID
		if err == nil {
			productID = existing.ID
		} else {
			created, err := q.CreateProduct(ctx, coresql.CreateProductParams{
				ID:          platform.NewUUIDv7(),
				CategoryID:  catIDs[p.CategorySlug],
				Slug:        p.Slug,
				Title:       p.Title,
				Description: p.Description,
				Status:      "active",
				ImageUrls:   emptyImages,
			})
			if err != nil {
				return fmt.Errorf("seed product %s: %w", p.Slug, err)
			}
			productID = created.ID
		}

		for _, sku := range p.Skus {
			attrsRaw, err := json.Marshal(sku.Attributes)
			if err != nil {
				return err
			}
			if _, err := q.UpsertSkuByCode(ctx, coresql.UpsertSkuByCodeParams{
				ID:         platform.NewUUIDv7(),
				ProductID:  productID,
				SkuCode:    sku.Code,
				Attributes: attrsRaw,
				PriceMinor: sku.PriceMinor,
				Currency:   currency,
				StockQty:   sku.StockQty,
				IsActive:   true,
			}); err != nil {
				return fmt.Errorf("seed sku %s: %w", sku.Code, err)
			}
		}
	}

	return nil
}

func ensureUser(ctx context.Context, pool *pgxpool.Pool, email, password, displayName, role string) error {
	q := coresql.New(pool)
	if _, err := q.GetUserByEmail(ctx, email); err == nil {
		return nil
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = q.CreateUser(ctx, coresql.CreateUserParams{
		ID:           platform.NewUUIDv7(),
		Email:        email,
		PasswordHash: string(hash),
		DisplayName:  displayName,
		Role:         role,
	})
	return err
}
