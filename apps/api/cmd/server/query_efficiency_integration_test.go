//go:build integration

package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hasnahena/apps/api/internal/handlers"
	"hasnahena/apps/api/internal/repositories"
	"hasnahena/apps/api/internal/services"
)

type cmdQueryTracer struct {
	mu      sync.Mutex
	queries []string
}

func (q *cmdQueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	q.mu.Lock()
	q.queries = append(q.queries, data.SQL)
	q.mu.Unlock()
	return ctx
}

func (q *cmdQueryTracer) TraceQueryEnd(_ context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {}

func (q *cmdQueryTracer) reset() {
	q.mu.Lock()
	q.queries = nil
	q.mu.Unlock()
}

func (q *cmdQueryTracer) snapshot() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]string, len(q.queries))
	copy(out, q.queries)
	return out
}

func countAuthQueries(queries []string) int {
	n := 0
	for _, q := range queries {
		if strings.Contains(q, "token_blacklist") || strings.Contains(q, "role::text") {
			n++
		}
	}
	return n
}

func newTracedServerRouter(t *testing.T) (chi.Router, *repositories.UserRepository, *cmdQueryTracer) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}

	tracer := &cmdQueryTracer{}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	cfg.ConnConfig.Tracer = tracer

	tracedPool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("connect traced pool: %v", err)
	}
	t.Cleanup(tracedPool.Close)

	userRepo := repositories.NewUserRepository(tracedPool)
	securityService := services.NewSecurityService(tracedPool)
	authService := services.NewAuthService(userRepo, securityService, nil, testJWTSecret, 3600)

	r := chi.NewRouter()
	mountRoutes(r, routerDeps{
		auth:            handlers.NewAuthHandler(authService, securityService),
		dashboard:       handlers.NewDashboardHandler(authService, securityService, userRepo, nil),
		db:              tracedPool,
		emailConfigured: func() bool { return false },
	})
	return r, userRepo, tracer
}

func seedEfficiencyUser(t *testing.T, id, phone, role, status string) string {
	t.Helper()
	_, err := testPool.Exec(context.Background(), `
		INSERT INTO users (id, phone, email, "passwordHash", role, status,
			"nameEn", "fatherName", "motherName", "createdAt", "updatedAt")
		VALUES ($1, $2, $3, 'x', $4::"UserRole", $5::"UserStatus", 'Efficiency Test', 'F', 'M', NOW(), NOW())
		ON CONFLICT (id) DO UPDATE
		SET role = EXCLUDED.role, status = EXCLUDED.status, "updatedAt" = NOW()
	`, id, phone, id+"@efficiency.test", role, status)
	if err != nil {
		t.Fatalf("seed efficiency user %s: %v", id, err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM token_blacklist WHERE "userId" = $1`, id)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, id)
	})
	return id
}

func mintTokenWithIssuedAt(t *testing.T, userID, role string, issuedAt, exp time.Time) string {
	t.Helper()
	b64 := func(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
	header := b64([]byte(`{"alg":"HS256","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{
		"sub":  userID,
		"role": role,
		"iat":  float64(issuedAt.UnixMilli()) / 1000,
		"exp":  exp.Unix(),
	})
	payload := b64(claims)
	mac := hmac.New(sha256.New, []byte(testJWTSecret))
	mac.Write([]byte(header + "." + payload))
	return header + "." + payload + "." + b64(mac.Sum(nil))
}

func TestAdminRouteUsesSingleAuthQueryAndEnforcesRevocation(t *testing.T) {
	if testPool == nil {
		t.Skip("TEST_DATABASE_URL not set")
	}

	r, userRepo, tracer := newTracedServerRouter(t)
	ctx := context.Background()

	adminID := seedEfficiencyUser(t, "qe-auth-admin", "01988800001", "ADMIN", "ACTIVE")
	suspID := seedEfficiencyUser(t, "qe-auth-susp", "01988800002", "ADMIN", "SUSPENDED")
	memberID := seedEfficiencyUser(t, "qe-auth-member", "01988800003", "MEMBER", "ACTIVE")

	// 1. Authorized admin hitting an admin route executes RequireRoles middleware + handler
	//    with exactly 1 auth DB query (down from 6).
	validToken := mintTokenWithIssuedAt(t, adminID, "ADMIN", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	tracer.reset()
	rec := do(t, r, http.MethodGet, "/v1/dashboard/admin", validToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/dashboard/admin status = %d: %s", rec.Code, rec.Body.String())
	}
	if authCount := countAuthQueries(tracer.snapshot()); authCount != 1 {
		t.Fatalf("admin request ran %d auth DB queries, want 1:\n%v", authCount, tracer.snapshot())
	}
	if total := len(tracer.snapshot()); total != 4 {
		t.Fatalf("admin dashboard ran %d total DB queries (want 1 auth + 3 dashboard):\n%v", total, tracer.snapshot())
	}

	// 2. Suspended user still refused in 1 DB query.
	suspToken := mintTokenWithIssuedAt(t, suspID, "ADMIN", time.Now(), time.Now().Add(time.Hour))
	tracer.reset()
	rec = do(t, r, http.MethodGet, "/v1/dashboard/admin", suspToken)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("suspended admin status = %d, want 401", rec.Code)
	}
	if authCount := countAuthQueries(tracer.snapshot()); authCount != 1 {
		t.Fatalf("suspended admin ran %d auth queries, want 1", authCount)
	}

	// 3. Escalated role claim (MEMBER presenting ADMIN claim) still refused in 1 DB query.
	escalatedToken := mintTokenWithIssuedAt(t, memberID, "ADMIN", time.Now(), time.Now().Add(time.Hour))
	tracer.reset()
	rec = do(t, r, http.MethodGet, "/v1/dashboard/admin", escalatedToken)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("escalated role claim status = %d, want 401", rec.Code)
	}
	if authCount := countAuthQueries(tracer.snapshot()); authCount != 1 {
		t.Fatalf("escalated role check ran %d auth queries, want 1", authCount)
	}

	// 4. Logged-out (blacklisted) token refused in 1 DB query.
	blacklistedToken := mintTokenWithIssuedAt(t, adminID, "ADMIN", time.Now().Add(-2*time.Minute), time.Now().Add(time.Hour))
	logoutRec := do(t, r, http.MethodPost, "/v1/auth/logout", blacklistedToken)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("logout status = %d: %s", logoutRec.Code, logoutRec.Body.String())
	}
	tracer.reset()
	rec = do(t, r, http.MethodGet, "/v1/dashboard/admin", blacklistedToken)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("logged-out token status = %d, want 401", rec.Code)
	}
	if authCount := countAuthQueries(tracer.snapshot()); authCount != 1 {
		t.Fatalf("blacklisted token check ran %d auth queries, want 1", authCount)
	}

	// 5. User-wide password-reset revocation marker blocks tokens issued before cutoff in 1 DB query.
	oldPasswordToken := mintTokenWithIssuedAt(t, adminID, "ADMIN", time.Now().Add(-2*time.Hour), time.Now().Add(time.Hour))
	if err := userRepo.RevokeAllUserTokens(ctx, adminID, "password_reset", 2*time.Hour); err != nil {
		t.Fatalf("RevokeAllUserTokens (password_reset): %v", err)
	}
	tracer.reset()
	rec = do(t, r, http.MethodGet, "/v1/dashboard/admin", oldPasswordToken)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("password_reset revoked token status = %d, want 401", rec.Code)
	}
	if authCount := countAuthQueries(tracer.snapshot()); authCount != 1 {
		t.Fatalf("user-revoked check ran %d auth queries, want 1", authCount)
	}

	// 6. Email-change revocation marker immediately rejects pre-cutoff tokens too.
	preEmailToken := mintTokenWithIssuedAt(t, adminID, "ADMIN", time.Now().Add(-5*time.Second), time.Now().Add(time.Hour))
	if err := userRepo.RevokeAllUserTokens(ctx, adminID, repositories.EmailChangeRevocationReason, time.Hour); err != nil {
		t.Fatalf("RevokeAllUserTokens (email_change): %v", err)
	}
	tracer.reset()
	rec = do(t, r, http.MethodGet, "/v1/dashboard/admin", preEmailToken)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("email_change revoked token status = %d, want 401", rec.Code)
	}
	if authCount := countAuthQueries(tracer.snapshot()); authCount != 1 {
		t.Fatalf("email_change revoked check ran %d auth queries, want 1", authCount)
	}

	// 7. Token issued after the email-change marker succeeds again in 1 auth query.
	time.Sleep(20 * time.Millisecond)
	freshToken := mintTokenWithIssuedAt(t, adminID, "ADMIN", time.Now(), time.Now().Add(time.Hour))
	tracer.reset()
	rec = do(t, r, http.MethodGet, "/v1/dashboard/admin", freshToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("fresh post-revocation token status = %d: %s", rec.Code, rec.Body.String())
	}
	if authCount := countAuthQueries(tracer.snapshot()); authCount != 1 {
		t.Fatalf("fresh token check ran %d auth queries, want 1", authCount)
	}

	// 8. Deleted user refused in 1 DB query.
	if _, err := testPool.Exec(ctx, `DELETE FROM token_blacklist WHERE "userId" = $1`, adminID); err != nil {
		t.Fatalf("cleanup blacklist: %v", err)
	}
	if _, err := testPool.Exec(ctx, `DELETE FROM users WHERE id = $1`, adminID); err != nil {
		t.Fatalf("delete admin user: %v", err)
	}
	tracer.reset()
	rec = do(t, r, http.MethodGet, "/v1/dashboard/admin", freshToken)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("deleted user token status = %d, want 401", rec.Code)
	}
	if authCount := countAuthQueries(tracer.snapshot()); authCount != 1 {
		t.Fatalf("deleted user check ran %d auth queries, want 1", authCount)
	}
}
