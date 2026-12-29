package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/brionac626/commerce-backend/internal/db/coresql"
	"github.com/brionac626/commerce-backend/internal/platform"
)

const (
	RoleCustomer = "customer"
	RoleAdmin    = "admin"
)

// UserDTO matches the OpenAPI User schema.
type UserDTO struct {
	ID          uuid.UUID `json:"id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"displayName"`
	Role        string    `json:"role"`
	CreatedAt   time.Time `json:"createdAt"`
}

// AuthTokenResponse matches the OpenAPI AuthTokenResponse schema.
type AuthTokenResponse struct {
	AccessToken      string  `json:"accessToken"`
	RefreshToken     string  `json:"refreshToken"`
	ExpiresInSeconds int     `json:"expiresInSeconds"`
	User             UserDTO `json:"user"`
}

// Claims holds validated JWT access token claims.
type Claims struct {
	Role  string `json:"role"`
	Email string `json:"email"`
	jwt.RegisteredClaims
}

// Service implements authentication, bcrypt password hashing, JWT issuance, and refresh rotation.
type Service struct {
	pool       *pgxpool.Pool
	queries    *coresql.Queries
	jwtSecret  []byte
	accessTTL  time.Duration
	refreshTTL time.Duration
	bcryptCost int
}

// NewService constructs an auth Service.
func NewService(pool *pgxpool.Pool, jwtSecret string, accessTTL, refreshTTL time.Duration) *Service {
	if accessTTL <= 0 {
		accessTTL = 15 * time.Minute
	}
	if refreshTTL <= 0 {
		refreshTTL = 7 * 24 * time.Hour
	}
	return &Service{
		pool:       pool,
		queries:    coresql.New(pool),
		jwtSecret:  []byte(jwtSecret),
		accessTTL:  accessTTL,
		refreshTTL: refreshTTL,
		bcryptCost: bcrypt.DefaultCost,
	}
}

// Register creates a new customer account and issues a token pair.
func (s *Service) Register(ctx context.Context, email, password, displayName string) (AuthTokenResponse, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	displayName = strings.TrimSpace(displayName)

	if _, err := mail.ParseAddress(email); err != nil {
		return AuthTokenResponse{}, platform.ValidationError("email 格式不正確")
	}
	if len(password) < 8 {
		return AuthTokenResponse{}, platform.ValidationError("password 長度至少需要 8 個字元")
	}
	if len(displayName) == 0 || len(displayName) > 80 {
		return AuthTokenResponse{}, platform.ValidationError("displayName 長度必須介於 1 至 80 字元")
	}

	hashBytes, err := bcrypt.GenerateFromPassword([]byte(password), s.bcryptCost)
	if err != nil {
		return AuthTokenResponse{}, fmt.Errorf("hash password: %w", err)
	}

	user, err := s.queries.CreateUser(ctx, coresql.CreateUserParams{
		ID:           platform.NewUUIDv7(),
		Email:        email,
		PasswordHash: string(hashBytes),
		DisplayName:  displayName,
		Role:         RoleCustomer,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return AuthTokenResponse{}, platform.Conflict("email-already-exists", "此 Email 已被註冊")
		}
		return AuthTokenResponse{}, fmt.Errorf("create user: %w", err)
	}

	return s.issueTokenPair(ctx, toUserDTO(user))
}

// Login validates credentials and returns a fresh token pair.
func (s *Service) Login(ctx context.Context, email, password string) (AuthTokenResponse, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	if email == "" || password == "" {
		return AuthTokenResponse{}, platform.Unauthorized("invalid-credentials", "帳號或密碼錯誤")
	}

	user, err := s.queries.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AuthTokenResponse{}, platform.Unauthorized("invalid-credentials", "帳號或密碼錯誤")
		}
		return AuthTokenResponse{}, fmt.Errorf("get user by email: %w", err)
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return AuthTokenResponse{}, platform.Unauthorized("invalid-credentials", "帳號或密碼錯誤")
	}

	return s.issueTokenPair(ctx, toUserDTO(user))
}

// Refresh rotates a valid opaque refresh token and issues a new token pair.
func (s *Service) Refresh(ctx context.Context, refreshToken string) (AuthTokenResponse, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return AuthTokenResponse{}, platform.Unauthorized("invalid-refresh-token", "無效的 Refresh Token")
	}

	tokenHash := hashToken(refreshToken)
	stored, err := s.queries.GetRefreshTokenByHash(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AuthTokenResponse{}, platform.Unauthorized("invalid-refresh-token", "無效的 Refresh Token")
		}
		return AuthTokenResponse{}, fmt.Errorf("get refresh token: %w", err)
	}
	if stored.RevokedAt != nil || time.Now().After(stored.ExpiresAt) {
		return AuthTokenResponse{}, platform.Unauthorized("expired-refresh-token", "Refresh Token 已失效或過期")
	}

	if err := s.queries.RevokeRefreshToken(ctx, stored.ID); err != nil {
		return AuthTokenResponse{}, fmt.Errorf("revoke refresh token: %w", err)
	}

	user, err := s.queries.GetUserByID(ctx, stored.UserID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AuthTokenResponse{}, platform.Unauthorized("user-not-found", "使用者不存在")
		}
		return AuthTokenResponse{}, fmt.Errorf("get user by id: %w", err)
	}

	return s.issueTokenPair(ctx, toUserDTO(user))
}

// GetMe fetches the user profile for the given user ID.
func (s *Service) GetMe(ctx context.Context, userID uuid.UUID) (UserDTO, error) {
	user, err := s.queries.GetUserByID(ctx, userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return UserDTO{}, platform.Unauthorized("user-not-found", "找不到登入使用者")
		}
		return UserDTO{}, fmt.Errorf("get current user: %w", err)
	}
	return toUserDTO(user), nil
}

// ParseAccessToken validates an HS256 JWT access token and returns its claims.
func (s *Service) ParseAccessToken(tokenStr string) (*Claims, error) {
	claims := &Claims{}
	parsed, err := jwt.ParseWithClaims(tokenStr, claims, func(token *jwt.Token) (any, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return s.jwtSecret, nil
	})
	if err != nil || !parsed.Valid {
		return nil, platform.Unauthorized("invalid-token", "Access Token 無效或已過期")
	}
	return claims, nil
}

func (s *Service) issueTokenPair(ctx context.Context, user UserDTO) (AuthTokenResponse, error) {
	now := time.Now().UTC()
	claims := &Claims{
		Role:  user.Role,
		Email: user.Email,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   user.ID.String(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(s.accessTTL)),
			ID:        platform.NewUUIDv7().String(),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	accessToken, err := token.SignedString(s.jwtSecret)
	if err != nil {
		return AuthTokenResponse{}, fmt.Errorf("sign access token: %w", err)
	}

	rawRefresh := make([]byte, 32)
	if _, err := rand.Read(rawRefresh); err != nil {
		return AuthTokenResponse{}, fmt.Errorf("generate refresh token: %w", err)
	}
	refreshToken := hex.EncodeToString(rawRefresh)

	if _, err := s.queries.CreateRefreshToken(ctx, coresql.CreateRefreshTokenParams{
		ID:        platform.NewUUIDv7(),
		UserID:    user.ID,
		TokenHash: hashToken(refreshToken),
		ExpiresAt: now.Add(s.refreshTTL),
	}); err != nil {
		return AuthTokenResponse{}, fmt.Errorf("persist refresh token: %w", err)
	}

	return AuthTokenResponse{
		AccessToken:      accessToken,
		RefreshToken:     refreshToken,
		ExpiresInSeconds: int(s.accessTTL.Seconds()),
		User:             user,
	}, nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func toUserDTO(u coresql.User) UserDTO {
	return UserDTO{
		ID:          u.ID,
		Email:       u.Email,
		DisplayName: u.DisplayName,
		Role:        u.Role,
		CreatedAt:   u.CreatedAt,
	}
}
