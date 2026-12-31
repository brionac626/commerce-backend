# Commerce Backend (`commerce-backend`)

單品牌範本電商微服務 Demo 的 **Repo 4**，採用 **Go `1.27.5` + Echo v4 (`v4.16+`) + `sqlc` + `pgx/v5`**，專注實作核心電商與後台 API 服務：

- **`commerce-core` (`:8080`)**：模組化單體核心服務（`auth`、`catalog`、`media`、`cart`、`order`、`admin`、`outbox`）。
- **`seed` CLI**：冪等展示資料與預設帳號寫入工具。

Mock 金流微服務已獨立拆分至 [`brionac626/payment-mock-service`](https://github.com/brionac626/payment-mock-service)（`:8081`），本專案透過官方零外部依賴 Go SDK (`github.com/brionac626/payment-mock-service/pkg/mockpay`) 進行跨服務呼叫與 HMAC-SHA256 Webhook 驗簽。

API 單一真相契約位於兄弟 Repo `commerce-docs-hub/specs/{commerce-core,payment-mock}.openapi.yaml`。

## 目錄結構

```text
commerce-backend/
├── cmd/
│   ├── commerce-core/       # 核心電商與後台 API (:8080)
│   └── seed/                # 冪等展示資料 Seed CLI
├── db/
│   ├── migrations/
│   │   └── commerce_core/   # goose commerce_core 資料庫遷移腳本
│   └── queries/
│       └── commerce_core/   # sqlc SQL 查詢定義
├── internal/
│   ├── adapters/
│   │   ├── paymentmock/     # PaymentProvider 實作（封裝 pkg/mockpay SDK）
│   │   └── s3storage/       # StorageProvider 實作（MinIO / S3 相容）
│   ├── app/                 # Echo 路由與依賴組裝
│   ├── config/              # brand.yaml 與環境變數設定
│   ├── db/coresql/          # sqlc 產生之 pgx/v5 程式碼
│   ├── modules/             # auth / catalog / media / cart / order / admin / outbox
│   ├── platform/            # Echo middleware、RFC 7807 ProblemDetail、slog、pgxpool、redis
│   └── ports/               # 跨模組與外部整合介面定義
├── tests/integration/       # 真實基礎設施 E2E 與併發防超賣整合測試
├── brand.yaml               # 單品牌範本組態
├── Dockerfile               # 多階段 golang:1.27.5-alpine (commerce-core / seed)
└── sqlc.yaml
```

## 快速啟動

### 1. 啟動基礎設施（由 Repo 1 統一編排）
```bash
docker compose -f ../commerce-docs-hub/infra/docker-compose.yml \
  --env-file ../commerce-docs-hub/infra/.env.example up -d
```

### 2. 寫入展示種子資料（冪等，可重複執行）
```bash
go run ./cmd/seed
```
預設帳號：
- 管理員：`admin@commerce.local` / `Admin1234!`
- 示範會員：`customer@commerce.local` / `Customer1234!`

### 3. 本機啟動獨立 `payment-mock-service` 與 `commerce-core`
```bash
# 終端機 1：啟動獨立 payment-mock-service (:8081，可選 Memory / SQLite / PostgreSQL)
# 於 ../payment-mock-service 執行：
go run ./cmd/server
# 開發者控制台：http://localhost:8081/console

# 終端機 2：啟動 commerce-core (:8080)
go run ./cmd/commerce-core
```

或透過 Docker Compose Profile 一鍵建置並啟動後端與獨立金流服務（預設讀取 sibling `../../payment-mock-service`，也可透過 `PAYMENT_MOCK_CONTEXT` 覆寫為遠端 Git URL）：
```bash
docker compose -f ../commerce-docs-hub/infra/docker-compose.yml \
  --env-file ../commerce-docs-hub/infra/.env.example --profile backend up -d --build
```

## 驗證指令

```bash
sqlc generate
go vet ./...
golangci-lint run ./...
go test -race -v ./...

# 搭配已啟動之獨立 payment-mock-service 執行整合測試
COMMERCE_TEST_PAYMENT_MOCK_URL=http://127.0.0.1:8081 \
COMMERCE_TEST_PAYMENT_API_KEY=dev-merchant-api-key \
COMMERCE_TEST_PAYMENT_WEBHOOK_SECRET=dev-webhook-hmac-secret \
go test -race -v ./tests/integration/...
```
