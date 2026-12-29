package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/brionac626/commerce-backend/internal/db/coresql"
	"github.com/brionac626/commerce-backend/internal/platform"
	"github.com/brionac626/commerce-backend/internal/ports"
)

// CategoryDTO matches OpenAPI Category schema.
type CategoryDTO struct {
	ID        uuid.UUID  `json:"id"`
	ParentID  *uuid.UUID `json:"parentId"`
	Slug      string     `json:"slug"`
	Name      string     `json:"name"`
	SortOrder int32      `json:"sortOrder"`
	IsActive  bool       `json:"isActive"`
}

// CategoryInput matches OpenAPI CategoryInput schema.
type CategoryInput struct {
	ParentID  *uuid.UUID `json:"parentId"`
	Slug      string     `json:"slug"`
	Name      string     `json:"name"`
	SortOrder int32      `json:"sortOrder"`
	IsActive  *bool      `json:"isActive"`
}

// ProductSkuDTO matches OpenAPI ProductSku schema.
type ProductSkuDTO struct {
	ID         uuid.UUID         `json:"id"`
	SkuCode    string            `json:"skuCode"`
	Attributes map[string]string `json:"attributes"`
	Price      platform.Money    `json:"price"`
	StockQty   int32             `json:"stockQty"`
	IsActive   bool              `json:"isActive"`
}

// ProductDTO matches OpenAPI Product schema.
type ProductDTO struct {
	ID          uuid.UUID       `json:"id"`
	Slug        string          `json:"slug"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Status      string          `json:"status"`
	CategoryID  uuid.UUID       `json:"categoryId"`
	ImageURLs   []string        `json:"imageUrls"`
	Skus        []ProductSkuDTO `json:"skus"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
}

// SkuInput matches ProductInput.skus[] items.
type SkuInput struct {
	SkuCode    string            `json:"skuCode"`
	Attributes map[string]string `json:"attributes"`
	Price      platform.Money    `json:"price"`
	StockQty   int32             `json:"stockQty"`
	IsActive   *bool             `json:"isActive"`
}

// ProductInput matches OpenAPI ProductInput schema.
type ProductInput struct {
	Slug        string     `json:"slug"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Status      string     `json:"status"`
	CategoryID  uuid.UUID  `json:"categoryId"`
	ImageURLs   []string   `json:"imageUrls"`
	Skus        []SkuInput `json:"skus"`
}

// ProductListFilter defines query parameters for public and admin product listing.
type ProductListFilter struct {
	CategorySlug string
	Status       string
	Query        string
	MinPrice     *int64
	MaxPrice     *int64
	Sort         string // newest | price_asc | price_desc
	Page         int
	PageSize     int
	OnlyActive   bool
}

// ProductListResponse matches OpenAPI ProductListResponse schema.
type ProductListResponse struct {
	Items      []ProductDTO            `json:"items"`
	Pagination platform.PaginationMeta `json:"pagination"`
}

// Service implements catalog CRUD, public filtering, and ports.CatalogService.
type Service struct {
	pool    *pgxpool.Pool
	queries *coresql.Queries
}

var _ ports.CatalogService = (*Service)(nil)

func NewService(pool *pgxpool.Pool) *Service {
	return &Service{
		pool:    pool,
		queries: coresql.New(pool),
	}
}

func (s *Service) ListCategories(ctx context.Context, onlyActive bool) ([]CategoryDTO, error) {
	rows, err := s.queries.ListCategories(ctx, onlyActive)
	if err != nil {
		return nil, fmt.Errorf("list categories: %w", err)
	}
	items := make([]CategoryDTO, 0, len(rows))
	for _, r := range rows {
		items = append(items, toCategoryDTO(r))
	}
	return items, nil
}

func (s *Service) CreateCategory(ctx context.Context, input CategoryInput) (CategoryDTO, error) {
	slug := strings.TrimSpace(input.Slug)
	name := strings.TrimSpace(input.Name)
	if slug == "" || name == "" {
		return CategoryDTO{}, platform.ValidationError("slug 與 name 為必填欄位")
	}
	isActive := true
	if input.IsActive != nil {
		isActive = *input.IsActive
	}
	var parentID uuid.NullUUID
	if input.ParentID != nil {
		parentID = uuid.NullUUID{UUID: *input.ParentID, Valid: true}
	}

	row, err := s.queries.CreateCategory(ctx, coresql.CreateCategoryParams{
		ID:        platform.NewUUIDv7(),
		ParentID:  parentID,
		Slug:      slug,
		Name:      name,
		SortOrder: input.SortOrder,
		IsActive:  isActive,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return CategoryDTO{}, platform.Conflict("category-slug-exists", "分類 slug 已存在")
		}
		if isForeignKeyViolation(err) {
			return CategoryDTO{}, platform.ValidationError("指定的 parentId 不存在")
		}
		return CategoryDTO{}, fmt.Errorf("create category: %w", err)
	}
	return toCategoryDTO(row), nil
}

func (s *Service) UpdateCategory(ctx context.Context, id uuid.UUID, input CategoryInput) (CategoryDTO, error) {
	slug := strings.TrimSpace(input.Slug)
	name := strings.TrimSpace(input.Name)
	if slug == "" || name == "" {
		return CategoryDTO{}, platform.ValidationError("slug 與 name 為必填欄位")
	}
	isActive := true
	if input.IsActive != nil {
		isActive = *input.IsActive
	}
	var parentID uuid.NullUUID
	if input.ParentID != nil {
		if *input.ParentID == id {
			return CategoryDTO{}, platform.ValidationError("parentId 不可指向分類本身")
		}
		parentID = uuid.NullUUID{UUID: *input.ParentID, Valid: true}
	}

	row, err := s.queries.UpdateCategory(ctx, coresql.UpdateCategoryParams{
		ID:        id,
		ParentID:  parentID,
		Slug:      slug,
		Name:      name,
		SortOrder: input.SortOrder,
		IsActive:  isActive,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return CategoryDTO{}, platform.NotFound("category-not-found", "找不到指定分類")
		}
		if isUniqueViolation(err) {
			return CategoryDTO{}, platform.Conflict("category-slug-exists", "分類 slug 已存在")
		}
		return CategoryDTO{}, fmt.Errorf("update category: %w", err)
	}
	return toCategoryDTO(row), nil
}

func (s *Service) DeleteCategory(ctx context.Context, id uuid.UUID) error {
	count, err := s.queries.CountProductsByCategory(ctx, id)
	if err != nil {
		return fmt.Errorf("count products by category: %w", err)
	}
	if count > 0 {
		return platform.Conflict("category-in-use", "此分類下仍有商品，無法刪除")
	}
	affected, err := s.queries.DeleteCategory(ctx, id)
	if err != nil {
		return fmt.Errorf("delete category: %w", err)
	}
	if affected == 0 {
		return platform.NotFound("category-not-found", "找不到指定分類")
	}
	return nil
}

func (s *Service) ListProducts(ctx context.Context, filter ProductListFilter) (ProductListResponse, error) {
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.PageSize < 1 {
		filter.PageSize = 20
	}

	where := make([]string, 0, 5)
	args := make([]any, 0, 8)
	addArg := func(val any) string {
		args = append(args, val)
		return fmt.Sprintf("$%d", len(args))
	}

	if filter.OnlyActive {
		where = append(where, "p.status = 'active'")
	} else if filter.Status != "" {
		where = append(where, fmt.Sprintf("p.status = %s", addArg(filter.Status)))
	}
	if filter.CategorySlug != "" {
		where = append(where, fmt.Sprintf("c.slug = %s", addArg(filter.CategorySlug)))
	}
	if q := strings.TrimSpace(filter.Query); q != "" {
		p := addArg("%" + q + "%")
		where = append(where, fmt.Sprintf("(p.title ILIKE %s OR p.description ILIKE %s)", p, p))
	}
	if filter.MinPrice != nil {
		p := addArg(*filter.MinPrice)
		where = append(where, fmt.Sprintf("EXISTS (SELECT 1 FROM product_skus ps WHERE ps.product_id = p.id AND ps.is_active = true AND ps.price_minor >= %s)", p))
	}
	if filter.MaxPrice != nil {
		p := addArg(*filter.MaxPrice)
		where = append(where, fmt.Sprintf("EXISTS (SELECT 1 FROM product_skus ps WHERE ps.product_id = p.id AND ps.is_active = true AND ps.price_minor <= %s)", p))
	}

	whereSQL := ""
	if len(where) > 0 {
		whereSQL = "WHERE " + strings.Join(where, " AND ")
	}

	countSQL := fmt.Sprintf(`
		SELECT COUNT(*)::int
		FROM products p
		JOIN categories c ON c.id = p.category_id
		%s`, whereSQL)

	var totalItems int
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&totalItems); err != nil {
		return ProductListResponse{}, fmt.Errorf("count products: %w", err)
	}

	orderBy := "p.created_at DESC"
	switch filter.Sort {
	case "price_asc":
		orderBy = "COALESCE((SELECT MIN(ps.price_minor) FROM product_skus ps WHERE ps.product_id = p.id AND ps.is_active = true), 9223372036854775807) ASC, p.created_at DESC"
	case "price_desc":
		orderBy = "COALESCE((SELECT MAX(ps.price_minor) FROM product_skus ps WHERE ps.product_id = p.id AND ps.is_active = true), 0) DESC, p.created_at DESC"
	}

	limitPlaceholder := addArg(filter.PageSize)
	offsetPlaceholder := addArg((filter.Page - 1) * filter.PageSize)
	listSQL := fmt.Sprintf(`
		SELECT p.id, p.category_id, p.slug, p.title, p.description, p.status, p.image_urls, p.created_at, p.updated_at
		FROM products p
		JOIN categories c ON c.id = p.category_id
		%s
		ORDER BY %s
		LIMIT %s OFFSET %s`, whereSQL, orderBy, limitPlaceholder, offsetPlaceholder)

	rows, err := s.pool.Query(ctx, listSQL, args...)
	if err != nil {
		return ProductListResponse{}, fmt.Errorf("list products: %w", err)
	}
	defer rows.Close()

	products := make([]coresql.Product, 0)
	for rows.Next() {
		var p coresql.Product
		if err := rows.Scan(&p.ID, &p.CategoryID, &p.Slug, &p.Title, &p.Description, &p.Status, &p.ImageUrls, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return ProductListResponse{}, fmt.Errorf("scan product: %w", err)
		}
		products = append(products, p)
	}
	if err := rows.Err(); err != nil {
		return ProductListResponse{}, fmt.Errorf("iterate products: %w", err)
	}

	items, err := s.hydrateProducts(ctx, products, filter.OnlyActive)
	if err != nil {
		return ProductListResponse{}, err
	}

	return ProductListResponse{
		Items:      items,
		Pagination: platform.BuildPagination(filter.Page, filter.PageSize, totalItems),
	}, nil
}

func (s *Service) GetProductBySlug(ctx context.Context, slug string) (ProductDTO, error) {
	p, err := s.queries.GetActiveProductBySlug(ctx, slug)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ProductDTO{}, platform.NotFound("product-not-found", "找不到指定商品")
		}
		return ProductDTO{}, fmt.Errorf("get product by slug: %w", err)
	}
	items, err := s.hydrateProducts(ctx, []coresql.Product{p}, true)
	if err != nil {
		return ProductDTO{}, err
	}
	return items[0], nil
}

func (s *Service) GetProductByID(ctx context.Context, id uuid.UUID) (ProductDTO, error) {
	p, err := s.queries.GetProductByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ProductDTO{}, platform.NotFound("product-not-found", "找不到指定商品")
		}
		return ProductDTO{}, fmt.Errorf("get product by id: %w", err)
	}
	items, err := s.hydrateProducts(ctx, []coresql.Product{p}, false)
	if err != nil {
		return ProductDTO{}, err
	}
	return items[0], nil
}

func (s *Service) CreateProduct(ctx context.Context, input ProductInput) (ProductDTO, error) {
	if err := validateProductInput(input); err != nil {
		return ProductDTO{}, err
	}

	images := input.ImageURLs
	if images == nil {
		images = []string{}
	}
	imagesRaw, err := json.Marshal(images)
	if err != nil {
		return ProductDTO{}, fmt.Errorf("marshal imageUrls: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ProductDTO{}, fmt.Errorf("begin create product tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := coresql.New(tx)

	p, err := q.CreateProduct(ctx, coresql.CreateProductParams{
		ID:          platform.NewUUIDv7(),
		CategoryID:  input.CategoryID,
		Slug:        strings.TrimSpace(input.Slug),
		Title:       strings.TrimSpace(input.Title),
		Description: strings.TrimSpace(input.Description),
		Status:      input.Status,
		ImageUrls:   imagesRaw,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return ProductDTO{}, platform.Conflict("product-slug-exists", "商品 slug 已存在")
		}
		if isForeignKeyViolation(err) {
			return ProductDTO{}, platform.ValidationError("指定的 categoryId 不存在")
		}
		return ProductDTO{}, fmt.Errorf("insert product: %w", err)
	}

	skus := make([]ProductSkuDTO, 0, len(input.Skus))
	for _, skuIn := range input.Skus {
		attrs := skuIn.Attributes
		if attrs == nil {
			attrs = map[string]string{}
		}
		attrsRaw, err := json.Marshal(attrs)
		if err != nil {
			return ProductDTO{}, fmt.Errorf("marshal sku attributes: %w", err)
		}
		isActive := true
		if skuIn.IsActive != nil {
			isActive = *skuIn.IsActive
		}
		skuRow, err := q.CreateSku(ctx, coresql.CreateSkuParams{
			ID:         platform.NewUUIDv7(),
			ProductID:  p.ID,
			SkuCode:    strings.TrimSpace(skuIn.SkuCode),
			Attributes: attrsRaw,
			PriceMinor: skuIn.Price.AmountMinor,
			Currency:   strings.ToUpper(skuIn.Price.Currency),
			StockQty:   skuIn.StockQty,
			IsActive:   isActive,
		})
		if err != nil {
			if isUniqueViolation(err) {
				return ProductDTO{}, platform.Conflict("sku-code-exists", fmt.Sprintf("SKU 編號 %s 已存在", skuIn.SkuCode))
			}
			return ProductDTO{}, fmt.Errorf("insert sku: %w", err)
		}
		skus = append(skus, toSkuDTO(skuRow))
	}

	if err := tx.Commit(ctx); err != nil {
		return ProductDTO{}, fmt.Errorf("commit create product tx: %w", err)
	}

	return ProductDTO{
		ID:          p.ID,
		Slug:        p.Slug,
		Title:       p.Title,
		Description: p.Description,
		Status:      p.Status,
		CategoryID:  p.CategoryID,
		ImageURLs:   images,
		Skus:        skus,
		CreatedAt:   p.CreatedAt,
		UpdatedAt:   p.UpdatedAt,
	}, nil
}

func (s *Service) UpdateProduct(ctx context.Context, id uuid.UUID, input ProductInput) (ProductDTO, error) {
	if err := validateProductInput(input); err != nil {
		return ProductDTO{}, err
	}

	images := input.ImageURLs
	if images == nil {
		images = []string{}
	}
	imagesRaw, err := json.Marshal(images)
	if err != nil {
		return ProductDTO{}, fmt.Errorf("marshal imageUrls: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ProductDTO{}, fmt.Errorf("begin update product tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := coresql.New(tx)

	p, err := q.UpdateProduct(ctx, coresql.UpdateProductParams{
		ID:          id,
		CategoryID:  input.CategoryID,
		Slug:        strings.TrimSpace(input.Slug),
		Title:       strings.TrimSpace(input.Title),
		Description: strings.TrimSpace(input.Description),
		Status:      input.Status,
		ImageUrls:   imagesRaw,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ProductDTO{}, platform.NotFound("product-not-found", "找不到指定商品")
		}
		if isUniqueViolation(err) {
			return ProductDTO{}, platform.Conflict("product-slug-exists", "商品 slug 已存在")
		}
		if isForeignKeyViolation(err) {
			return ProductDTO{}, platform.ValidationError("指定的 categoryId 不存在")
		}
		return ProductDTO{}, fmt.Errorf("update product: %w", err)
	}

	keepCodes := make([]string, 0, len(input.Skus))
	for _, skuIn := range input.Skus {
		code := strings.TrimSpace(skuIn.SkuCode)
		keepCodes = append(keepCodes, code)
		attrs := skuIn.Attributes
		if attrs == nil {
			attrs = map[string]string{}
		}
		attrsRaw, err := json.Marshal(attrs)
		if err != nil {
			return ProductDTO{}, fmt.Errorf("marshal sku attributes: %w", err)
		}
		isActive := true
		if skuIn.IsActive != nil {
			isActive = *skuIn.IsActive
		}
		_, err = q.UpsertSkuByCode(ctx, coresql.UpsertSkuByCodeParams{
			ID:         platform.NewUUIDv7(),
			ProductID:  p.ID,
			SkuCode:    code,
			Attributes: attrsRaw,
			PriceMinor: skuIn.Price.AmountMinor,
			Currency:   strings.ToUpper(skuIn.Price.Currency),
			StockQty:   skuIn.StockQty,
			IsActive:   isActive,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ProductDTO{}, platform.Conflict("sku-code-conflict", fmt.Sprintf("SKU 編號 %s 已屬於其他商品", code))
			}
			return ProductDTO{}, fmt.Errorf("upsert sku: %w", err)
		}
	}

	if err := q.DeactivateProductSkusNotIn(ctx, coresql.DeactivateProductSkusNotInParams{
		ProductID: p.ID,
		Column2:   keepCodes,
	}); err != nil {
		return ProductDTO{}, fmt.Errorf("deactivate omitted skus: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return ProductDTO{}, fmt.Errorf("commit update product tx: %w", err)
	}

	return s.GetProductByID(ctx, p.ID)
}

func (s *Service) DeleteProduct(ctx context.Context, id uuid.UUID) error {
	refCount, err := s.queries.CountOrderItemsByProductID(ctx, id)
	if err != nil {
		return fmt.Errorf("count order items for product: %w", err)
	}
	if refCount > 0 {
		affected, err := s.queries.ArchiveProduct(ctx, id)
		if err != nil {
			return fmt.Errorf("archive product: %w", err)
		}
		if affected == 0 {
			return platform.NotFound("product-not-found", "找不到指定商品")
		}
		return nil
	}

	affected, err := s.queries.DeleteProduct(ctx, id)
	if err != nil {
		return fmt.Errorf("delete product: %w", err)
	}
	if affected == 0 {
		return platform.NotFound("product-not-found", "找不到指定商品")
	}
	return nil
}

// GetSkuSnapshot implements ports.CatalogService.
func (s *Service) GetSkuSnapshot(ctx context.Context, skuID uuid.UUID) (ports.SkuSnapshot, error) {
	row, err := s.queries.GetSkuWithProduct(ctx, skuID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ports.SkuSnapshot{}, platform.NotFound("sku-not-found", "找不到指定商品規格")
		}
		return ports.SkuSnapshot{}, fmt.Errorf("get sku snapshot: %w", err)
	}
	return ports.SkuSnapshot{
		ID:            row.ID,
		ProductID:     row.ProductID,
		ProductSlug:   row.ProductSlug,
		ProductTitle:  row.ProductTitle,
		ProductStatus: row.ProductStatus,
		ImageURLs:     decodeStringSlice(row.ProductImageUrls),
		SkuCode:       row.SkuCode,
		Attributes:    decodeStringMap(row.Attributes),
		Price: platform.Money{
			AmountMinor: row.PriceMinor,
			Currency:    strings.TrimSpace(row.Currency),
		},
		StockQty: row.StockQty,
		IsActive: row.IsActive,
	}, nil
}

// LockSkusTx implements ports.CatalogService with deterministic ascending ID locking.
func (s *Service) LockSkusTx(ctx context.Context, tx pgx.Tx, skuIDs []uuid.UUID) (map[uuid.UUID]ports.SkuSnapshot, error) {
	q := coresql.New(tx)
	rows, err := q.LockSkusForUpdate(ctx, skuIDs)
	if err != nil {
		return nil, fmt.Errorf("lock skus for update: %w", err)
	}
	out := make(map[uuid.UUID]ports.SkuSnapshot, len(rows))
	for _, r := range rows {
		out[r.ID] = ports.SkuSnapshot{
			ID:            r.ID,
			ProductID:     r.ProductID,
			ProductTitle:  r.ProductTitle,
			ProductStatus: r.ProductStatus,
			SkuCode:       r.SkuCode,
			Price: platform.Money{
				AmountMinor: r.PriceMinor,
				Currency:    strings.TrimSpace(r.Currency),
			},
			StockQty: r.StockQty,
			IsActive: r.IsActive,
		}
	}
	return out, nil
}

// DecrementStockTx implements ports.CatalogService.
func (s *Service) DecrementStockTx(ctx context.Context, tx pgx.Tx, skuID uuid.UUID, qty int32) error {
	return coresql.New(tx).DecrementSkuStock(ctx, coresql.DecrementSkuStockParams{
		ID:       skuID,
		StockQty: qty,
	})
}

// IncrementStockTx implements ports.CatalogService.
func (s *Service) IncrementStockTx(ctx context.Context, tx pgx.Tx, skuID uuid.UUID, qty int32) error {
	return coresql.New(tx).IncrementSkuStock(ctx, coresql.IncrementSkuStockParams{
		ID:       skuID,
		StockQty: qty,
	})
}

// ListLowStockSkus implements ports.CatalogService.
func (s *Service) ListLowStockSkus(ctx context.Context, threshold int32) ([]ports.LowStockSku, error) {
	rows, err := s.queries.ListLowStockSkus(ctx, threshold)
	if err != nil {
		return nil, fmt.Errorf("list low stock skus: %w", err)
	}
	out := make([]ports.LowStockSku, 0, len(rows))
	for _, r := range rows {
		out = append(out, ports.LowStockSku{
			SkuID:        r.SkuID,
			SkuCode:      r.SkuCode,
			ProductTitle: r.ProductTitle,
			StockQty:     r.StockQty,
		})
	}
	return out, nil
}

func (s *Service) hydrateProducts(ctx context.Context, products []coresql.Product, onlyActiveSkus bool) ([]ProductDTO, error) {
	if len(products) == 0 {
		return []ProductDTO{}, nil
	}
	ids := make([]uuid.UUID, 0, len(products))
	for _, p := range products {
		ids = append(ids, p.ID)
	}
	skuRows, err := s.queries.ListSkusByProductIDs(ctx, coresql.ListSkusByProductIDsParams{
		Column1: ids,
		Column2: onlyActiveSkus,
	})
	if err != nil {
		return nil, fmt.Errorf("list skus by product ids: %w", err)
	}

	skuMap := make(map[uuid.UUID][]ProductSkuDTO, len(products))
	for _, row := range skuRows {
		skuMap[row.ProductID] = append(skuMap[row.ProductID], toSkuDTO(row))
	}

	items := make([]ProductDTO, 0, len(products))
	for _, p := range products {
		skus := skuMap[p.ID]
		if skus == nil {
			skus = []ProductSkuDTO{}
		}
		items = append(items, ProductDTO{
			ID:          p.ID,
			Slug:        p.Slug,
			Title:       p.Title,
			Description: p.Description,
			Status:      p.Status,
			CategoryID:  p.CategoryID,
			ImageURLs:   decodeStringSlice(p.ImageUrls),
			Skus:        skus,
			CreatedAt:   p.CreatedAt,
			UpdatedAt:   p.UpdatedAt,
		})
	}
	return items, nil
}

func validateProductInput(input ProductInput) error {
	if strings.TrimSpace(input.Slug) == "" || strings.TrimSpace(input.Title) == "" {
		return platform.ValidationError("slug 與 title 為必填欄位")
	}
	if input.CategoryID == uuid.Nil {
		return platform.ValidationError("categoryId 為必填欄位")
	}
	switch input.Status {
	case "draft", "active", "archived":
	default:
		return platform.ValidationError("status 必須為 draft、active 或 archived")
	}
	if len(input.Skus) == 0 {
		return platform.ValidationError("商品至少需要一個 SKU")
	}
	seen := make(map[string]struct{}, len(input.Skus))
	for _, sku := range input.Skus {
		code := strings.TrimSpace(sku.SkuCode)
		if code == "" {
			return platform.ValidationError("skuCode 不可為空")
		}
		if _, dup := seen[code]; dup {
			return platform.ValidationError(fmt.Sprintf("重複的 skuCode: %s", code))
		}
		seen[code] = struct{}{}
		if sku.Price.AmountMinor < 0 {
			return platform.ValidationError("SKU 價格不可為負數")
		}
		if len(strings.TrimSpace(sku.Price.Currency)) != 3 {
			return platform.ValidationError("SKU 幣別須為 ISO-4217 三碼（例如 TWD）")
		}
		if sku.StockQty < 0 {
			return platform.ValidationError("SKU 庫存不可為負數")
		}
	}
	return nil
}

func toCategoryDTO(c coresql.Category) CategoryDTO {
	var parentID *uuid.UUID
	if c.ParentID.Valid {
		id := c.ParentID.UUID
		parentID = &id
	}
	return CategoryDTO{
		ID:        c.ID,
		ParentID:  parentID,
		Slug:      c.Slug,
		Name:      c.Name,
		SortOrder: c.SortOrder,
		IsActive:  c.IsActive,
	}
}

func toSkuDTO(r coresql.ProductSku) ProductSkuDTO {
	return ProductSkuDTO{
		ID:         r.ID,
		SkuCode:    r.SkuCode,
		Attributes: decodeStringMap(r.Attributes),
		Price: platform.Money{
			AmountMinor: r.PriceMinor,
			Currency:    strings.TrimSpace(r.Currency),
		},
		StockQty: r.StockQty,
		IsActive: r.IsActive,
	}
}

func decodeStringSlice(raw []byte) []string {
	if len(raw) == 0 {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func decodeStringMap(raw []byte) map[string]string {
	if len(raw) == 0 {
		return map[string]string{}
	}
	var out map[string]string
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return map[string]string{}
	}
	return out
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}
