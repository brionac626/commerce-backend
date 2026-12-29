package cart

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/brionac626/commerce-backend/internal/db/coresql"
	"github.com/brionac626/commerce-backend/internal/platform"
	"github.com/brionac626/commerce-backend/internal/ports"
)

const (
	cartCacheTTL  = 5 * time.Minute
	maxItemQty    = 99
	cartKeyPrefix = "cart:user:"
)

// CartItemDTO matches OpenAPI CartItem schema.
type CartItemDTO struct {
	SkuID        uuid.UUID         `json:"skuId"`
	ProductSlug  string            `json:"productSlug"`
	ProductTitle string            `json:"productTitle"`
	SkuCode      string            `json:"skuCode"`
	Attributes   map[string]string `json:"attributes"`
	ImageURL     *string           `json:"imageUrl"`
	UnitPrice    platform.Money    `json:"unitPrice"`
	Quantity     int32             `json:"quantity"`
	LineTotal    platform.Money    `json:"lineTotal"`
}

// CartDTO matches OpenAPI Cart schema.
type CartDTO struct {
	Items     []CartItemDTO  `json:"items"`
	Subtotal  platform.Money `json:"subtotal"`
	UpdatedAt time.Time      `json:"updatedAt"`
}

// MergeItem represents a guest cart line item to merge into an authenticated user's cart.
type MergeItem struct {
	SkuID    uuid.UUID `json:"skuId"`
	Quantity int32     `json:"quantity"`
}

// Service manages PostgreSQL-authoritative carts cached in Redis.
type Service struct {
	pool            *pgxpool.Pool
	queries         *coresql.Queries
	redis           *redis.Client
	catalog         ports.CatalogService
	defaultCurrency string
}

func NewService(pool *pgxpool.Pool, redisClient *redis.Client, catalog ports.CatalogService, defaultCurrency string) *Service {
	if defaultCurrency == "" {
		defaultCurrency = "TWD"
	}
	return &Service{
		pool:            pool,
		queries:         coresql.New(pool),
		redis:           redisClient,
		catalog:         catalog,
		defaultCurrency: defaultCurrency,
	}
}

// GetCart returns the user's cart (serving from Redis cache on hit).
func (s *Service) GetCart(ctx context.Context, userID uuid.UUID) (CartDTO, error) {
	if s.redis != nil {
		if raw, err := s.redis.Get(ctx, cartCacheKey(userID)).Bytes(); err == nil {
			var cached CartDTO
			if json.Unmarshal(raw, &cached) == nil {
				return cached, nil
			}
		}
	}

	dto, err := s.loadCartFromDB(ctx, userID)
	if err != nil {
		return CartDTO{}, err
	}

	s.setCache(ctx, userID, dto)
	return dto, nil
}

// UpsertItem inserts/updates a SKU quantity in the user's cart (quantity 0 deletes it).
func (s *Service) UpsertItem(ctx context.Context, userID, skuID uuid.UUID, qty int32) (CartDTO, error) {
	if qty < 0 || qty > maxItemQty {
		return CartDTO{}, platform.ValidationError("quantity 必須介於 0 與 99 之間")
	}

	cartRow, err := s.queries.EnsureCart(ctx, coresql.EnsureCartParams{
		ID:     platform.NewUUIDv7(),
		UserID: userID,
	})
	if err != nil {
		return CartDTO{}, fmt.Errorf("ensure cart: %w", err)
	}

	if qty == 0 {
		_, err = s.queries.DeleteCartItem(ctx, coresql.DeleteCartItemParams{
			CartID: cartRow.ID,
			SkuID:  skuID,
		})
		if err != nil {
			return CartDTO{}, fmt.Errorf("delete cart item: %w", err)
		}
	} else {
		snap, err := s.catalog.GetSkuSnapshot(ctx, skuID)
		if err != nil {
			return CartDTO{}, err
		}
		if !snap.IsActive || snap.ProductStatus != "active" {
			return CartDTO{}, platform.Conflict("sku-unavailable", "此商品規格目前無法購買")
		}
		if qty > snap.StockQty {
			return CartDTO{}, platform.Conflict("insufficient-stock", fmt.Sprintf("SKU %s 庫存不足，剩餘 %d 件。", snap.SkuCode, snap.StockQty))
		}
		if _, err := s.queries.UpsertCartItem(ctx, coresql.UpsertCartItemParams{
			ID:       platform.NewUUIDv7(),
			CartID:   cartRow.ID,
			SkuID:    skuID,
			Quantity: qty,
		}); err != nil {
			return CartDTO{}, fmt.Errorf("upsert cart item: %w", err)
		}
	}

	_ = s.queries.TouchCart(ctx, cartRow.ID)
	s.InvalidateCache(ctx, userID)
	return s.GetCart(ctx, userID)
}

// RemoveItem removes a SKU from the user's cart.
func (s *Service) RemoveItem(ctx context.Context, userID, skuID uuid.UUID) (CartDTO, error) {
	cartRow, err := s.queries.GetCartByUserID(ctx, userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return s.emptyCart(), nil
		}
		return CartDTO{}, fmt.Errorf("get cart: %w", err)
	}
	if _, err := s.queries.DeleteCartItem(ctx, coresql.DeleteCartItemParams{
		CartID: cartRow.ID,
		SkuID:  skuID,
	}); err != nil {
		return CartDTO{}, fmt.Errorf("remove cart item: %w", err)
	}
	_ = s.queries.TouchCart(ctx, cartRow.ID)
	s.InvalidateCache(ctx, userID)
	return s.GetCart(ctx, userID)
}

// MergeGuestCart merges anonymous LocalStorage cart items into the authenticated user's cart,
// capping each quantity to available stock and maxItemQty.
func (s *Service) MergeGuestCart(ctx context.Context, userID uuid.UUID, items []MergeItem) (CartDTO, error) {
	if len(items) == 0 {
		return s.GetCart(ctx, userID)
	}
	cartRow, err := s.queries.EnsureCart(ctx, coresql.EnsureCartParams{
		ID:     platform.NewUUIDv7(),
		UserID: userID,
	})
	if err != nil {
		return CartDTO{}, fmt.Errorf("ensure cart for merge: %w", err)
	}

	for _, item := range items {
		if item.Quantity <= 0 {
			continue
		}
		snap, err := s.catalog.GetSkuSnapshot(ctx, item.SkuID)
		if err != nil || !snap.IsActive || snap.ProductStatus != "active" || snap.StockQty <= 0 {
			continue
		}

		mergedQty := item.Quantity
		if existing, err := s.queries.GetCartItem(ctx, coresql.GetCartItemParams{
			CartID: cartRow.ID,
			SkuID:  item.SkuID,
		}); err == nil {
			mergedQty += existing.Quantity
		}
		if mergedQty > snap.StockQty {
			mergedQty = snap.StockQty
		}
		if mergedQty > maxItemQty {
			mergedQty = maxItemQty
		}

		if _, err := s.queries.UpsertCartItem(ctx, coresql.UpsertCartItemParams{
			ID:       platform.NewUUIDv7(),
			CartID:   cartRow.ID,
			SkuID:    item.SkuID,
			Quantity: mergedQty,
		}); err != nil {
			return CartDTO{}, fmt.Errorf("merge cart item: %w", err)
		}
	}

	_ = s.queries.TouchCart(ctx, cartRow.ID)
	s.InvalidateCache(ctx, userID)
	return s.GetCart(ctx, userID)
}

// ListRawItemsTx returns raw (skuID, quantity) pairs inside an order checkout transaction.
func (s *Service) ListRawItemsTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID) ([]coresql.CartItem, error) {
	return coresql.New(tx).ListCartItems(ctx, userID)
}

// ClearCartTx removes all items from the user's cart inside an order checkout transaction.
func (s *Service) ClearCartTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	return coresql.New(tx).ClearCart(ctx, userID)
}

// InvalidateCache evicts the user's cached cart entry from Redis.
func (s *Service) InvalidateCache(ctx context.Context, userID uuid.UUID) {
	if s.redis != nil {
		_ = s.redis.Del(ctx, cartCacheKey(userID)).Err()
	}
}

func (s *Service) loadCartFromDB(ctx context.Context, userID uuid.UUID) (CartDTO, error) {
	cartRow, err := s.queries.GetCartByUserID(ctx, userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return s.emptyCart(), nil
		}
		return CartDTO{}, fmt.Errorf("get cart row: %w", err)
	}

	rows, err := s.queries.ListCartItems(ctx, userID)
	if err != nil {
		return CartDTO{}, fmt.Errorf("list cart items: %w", err)
	}

	items := make([]CartItemDTO, 0, len(rows))
	var subtotalMinor int64
	currency := s.defaultCurrency

	for _, r := range rows {
		snap, err := s.catalog.GetSkuSnapshot(ctx, r.SkuID)
		if err != nil {
			continue
		}
		currency = snap.Price.Currency
		lineMinor := snap.Price.AmountMinor * int64(r.Quantity)
		subtotalMinor += lineMinor

		var img *string
		if len(snap.ImageURLs) > 0 {
			first := snap.ImageURLs[0]
			img = &first
		}
		items = append(items, CartItemDTO{
			SkuID:        snap.ID,
			ProductSlug:  snap.ProductSlug,
			ProductTitle: snap.ProductTitle,
			SkuCode:      snap.SkuCode,
			Attributes:   snap.Attributes,
			ImageURL:     img,
			UnitPrice:    snap.Price,
			Quantity:     r.Quantity,
			LineTotal: platform.Money{
				AmountMinor: lineMinor,
				Currency:    snap.Price.Currency,
			},
		})
	}

	return CartDTO{
		Items: items,
		Subtotal: platform.Money{
			AmountMinor: subtotalMinor,
			Currency:    currency,
		},
		UpdatedAt: cartRow.UpdatedAt,
	}, nil
}

func (s *Service) emptyCart() CartDTO {
	return CartDTO{
		Items: []CartItemDTO{},
		Subtotal: platform.Money{
			AmountMinor: 0,
			Currency:    s.defaultCurrency,
		},
		UpdatedAt: time.Now().UTC(),
	}
}

func (s *Service) setCache(ctx context.Context, userID uuid.UUID, dto CartDTO) {
	if s.redis == nil {
		return
	}
	raw, err := json.Marshal(dto)
	if err != nil {
		return
	}
	_ = s.redis.Set(ctx, cartCacheKey(userID), raw, cartCacheTTL).Err()
}

func cartCacheKey(userID uuid.UUID) string {
	return cartKeyPrefix + userID.String()
}
