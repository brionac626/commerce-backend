-- name: EnsureCart :one
INSERT INTO carts (id, user_id)
VALUES ($1, $2)
ON CONFLICT (user_id) DO UPDATE SET updated_at = carts.updated_at
RETURNING id, user_id, updated_at;

-- name: GetCartByUserID :one
SELECT id, user_id, updated_at
FROM carts
WHERE user_id = $1;

-- name: TouchCart :exec
UPDATE carts SET updated_at = now() WHERE id = $1;

-- name: ListCartItems :many
SELECT
    ci.id,
    ci.cart_id,
    ci.sku_id,
    ci.quantity
FROM cart_items ci
JOIN carts c ON c.id = ci.cart_id
WHERE c.user_id = $1
ORDER BY ci.id ASC;

-- name: GetCartItem :one
SELECT id, cart_id, sku_id, quantity
FROM cart_items
WHERE cart_id = $1 AND sku_id = $2;

-- name: UpsertCartItem :one
INSERT INTO cart_items (id, cart_id, sku_id, quantity)
VALUES ($1, $2, $3, $4)
ON CONFLICT (cart_id, sku_id) DO UPDATE
SET quantity = EXCLUDED.quantity
RETURNING id, cart_id, sku_id, quantity;

-- name: DeleteCartItem :execrows
DELETE FROM cart_items
WHERE cart_id = $1 AND sku_id = $2;

-- name: ClearCart :exec
DELETE FROM cart_items
WHERE cart_id = (SELECT id FROM carts WHERE user_id = $1);
