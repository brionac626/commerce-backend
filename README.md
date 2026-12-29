# Commerce Backend (`commerce-backend`)

單品牌範本電商微服務 Demo 的 **Repo 4**，採用 **Go `1.27.5` + Echo v4 (`v4.16+`) + `sqlc` + `pgx/v5`**，實作兩套獨立部署服務：

1. **`commerce-core` (`:8080`)**：模組化單體核心服務（`auth`、`catalog`、`media`、`cart`、`order`、`admin`、`outbox`）。
2. **`payment-mock-service` (`:8081`)**：獨立 Mock 金流微服務（完全不碰真實第三方支付，提供互動模擬結帳頁與 HMAC-SHA256 非同步 Webhook 回呼）。

API 單一真相契約位於兄弟 Repo `commerce-docs-hub/specs/{commerce-core,payment-mock}.openapi.yaml`。

## 目錄結構

```text
commerce-backend/
├── cmd/
│   ├── commerce-core/       # 核心電商與後台 API (:8080)
│   ├── payment-mock/        # 獨立 Mock 金流服務 (:8081)
│   └── seed/                # 冪等展示資料 Seed CLI
├── db/
│   ├── migrations/          # goose 雙資料庫遷移腳本
│   └── queries/             # sqlc SQL 查詢定義
├── internal/
│   ├── adapters/            # paymentmock (PaymentProvider) / s3storage (StorageProvider)
│   ├── app/                 # Echo 路由與依賴組裝
│   ├── config/              # brand.yaml 與環境變數設定
│   ├── db/                  # sqlc 產生之 pgx/v5 程式碼
│   ├── modules/             # auth / catalog / media / cart / order / admin / outbox
│   ├── paymentmock/         # payment-mock-service 業務邏輯與 HTML 模擬頁
│   ├── platform/            # Echo middleware、RFC 7807 ProblemDetail、slog、pgxpool、redis
│   └── ports/               # 跨模組與外部整合介面定義
├── tests/integration/       # 真實基礎設施 E2E 與併發防超賣整合測試
├── brand.yaml               # 單品牌範本組態
├── Dockerfile               # 多階段 golang:1.27.5-alpine (commerce-core / payment-mock / seed)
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

### 3. 啟動雙服務
```bash
go run ./cmd/payment-mock   # :8081
go run ./cmd/commerce-core  # :8080
```

或透過 Docker Compose Profile 一鍵建置並啟動雙服務：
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
```
