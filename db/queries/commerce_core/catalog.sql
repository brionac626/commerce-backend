-- name: ListCategories :many
SELECT id, parent_id, slug, name, sort_order, is_active
FROM categories
WHERE ($1::bool = false OR is_active = true)
ORDER BY sort_order ASC, name ASC;

-- name: GetCategoryByID :one
SELECT id, parent_id, slug, name, sort_order, is_active
FROM categories
WHERE id = $1;

-- name: GetCategoryBySlug :one
SELECT id, parent_id, slug, name, sort_order, is_active
FROM categories
WHERE slug = $1;

-- name: CreateCategory :one
INSERT INTO categories (id, parent_id, slug, name, sort_order, is_active)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, parent_id, slug, name, sort_order, is_active;

-- name: UpdateCategory :one
UPDATE categories
SET parent_id = $2, slug = $3, name = $4, sort_order = $5, is_active = $6
WHERE id = $1
RETURNING id, parent_id, slug, name, sort_order, is_active;

-- name: DeleteCategory :execrows
DELETE FROM categories WHERE id = $1;

-- name: CountProductsByCategory :one
SELECT COUNT(*)::int FROM products WHERE category_id = $1;

-- name: GetProductByID :one
SELECT id, category_id, slug, title, description, status, image_urls, created_at, updated_at
FROM products
WHERE id = $1;

-- name: GetActiveProductBySlug :one
SELECT id, category_id, slug, title, description, status, image_urls, created_at, updated_at
FROM products
WHERE slug = $1 AND status = 'active';

-- name: GetProductBySlug :one
SELECT id, category_id, slug, title, description, status, image_urls, created_at, updated_at
FROM products
WHERE slug = $1;

-- name: CreateProduct :one
INSERT INTO products (id, category_id, slug, title, description, status, image_urls)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING id, category_id, slug, title, description, status, image_urls, created_at, updated_at;

-- name: UpdateProduct :one
UPDATE products
SET category_id = $2,
    slug = $3,
    title = $4,
    description = $5,
    status = $6,
    image_urls = $7,
    updated_at = now()
WHERE id = $1
RETURNING id, category_id, slug, title, description, status, image_urls, created_at, updated_at;

-- name: ArchiveProduct :execrows
UPDATE products
SET status = 'archived', updated_at = now()
WHERE id = $1;

-- name: DeleteProduct :execrows
DELETE FROM products WHERE id = $1;

-- name: ListSkusByProductIDs :many
SELECT id, product_id, sku_code, attributes, price_minor, currency, stock_qty, is_active
FROM product_skus
WHERE product_id = ANY($1::uuid[])
  AND ($2::bool = false OR is_active = true)
ORDER BY sku_code ASC;

-- name: CreateSku :one
INSERT INTO product_skus (id, product_id, sku_code, attributes, price_minor, currency, stock_qty, is_active)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING id, product_id, sku_code, attributes, price_minor, currency, stock_qty, is_active;

-- name: UpsertSkuByCode :one
INSERT INTO product_skus (id, product_id, sku_code, attributes, price_minor, currency, stock_qty, is_active)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (sku_code) DO UPDATE
SET attributes = EXCLUDED.attributes,
    price_minor = EXCLUDED.price_minor,
    currency = EXCLUDED.currency,
    stock_qty = EXCLUDED.stock_qty,
    is_active = EXCLUDED.is_active
WHERE product_skus.product_id = EXCLUDED.product_id
RETURNING id, product_id, sku_code, attributes, price_minor, currency, stock_qty, is_active;

-- name: DeactivateProductSkusNotIn :exec
UPDATE product_skus
SET is_active = false
WHERE product_id = $1
  AND NOT (sku_code = ANY($2::text[]));

-- name: GetSkuWithProduct :one
SELECT
    s.id,
    s.product_id,
    s.sku_code,
    s.attributes,
    s.price_minor,
    s.currency,
    s.stock_qty,
    s.is_active,
    p.slug AS product_slug,
    p.title AS product_title,
    p.status AS product_status,
    p.image_urls AS product_image_urls
FROM product_skus s
JOIN products p ON p.id = s.product_id
WHERE s.id = $1;

-- name: LockSkusForUpdate :many
SELECT
    s.id,
    s.product_id,
    s.sku_code,
    s.price_minor,
    s.currency,
    s.stock_qty,
    s.is_active,
    p.title AS product_title,
    p.status AS product_status
FROM product_skus s
JOIN products p ON p.id = s.product_id
WHERE s.id = ANY($1::uuid[])
ORDER BY s.id ASC
FOR UPDATE OF s;

-- name: DecrementSkuStock :exec
UPDATE product_skus
SET stock_qty = stock_qty - $2
WHERE id = $1 AND stock_qty >= $2;

-- name: IncrementSkuStock :exec
UPDATE product_skus
SET stock_qty = stock_qty + $2
WHERE id = $1;

-- name: CountOrderItemsByProductID :one
SELECT COUNT(*)::int
FROM order_items oi
JOIN product_skus s ON s.id = oi.sku_id
WHERE s.product_id = $1;

-- name: ListLowStockSkus :many
SELECT
    s.id AS sku_id,
    s.sku_code,
    p.title AS product_title,
    s.stock_qty
FROM product_skus s
JOIN products p ON p.id = s.product_id
WHERE s.is_active = true
  AND p.status = 'active'
  AND s.stock_qty <= $1
ORDER BY s.stock_qty ASC, s.sku_code ASC
LIMIT 20;
