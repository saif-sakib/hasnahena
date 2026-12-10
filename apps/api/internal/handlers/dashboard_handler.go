package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	appmw "hasnahena/apps/api/internal/middleware"
	"hasnahena/apps/api/internal/repositories"
	"hasnahena/apps/api/internal/services"
	"hasnahena/apps/api/internal/utils"
)

type DashboardHandler struct {
	authService     *services.AuthService
	securityService *services.SecurityService
	emailService    *services.EmailService
	userRepo        *repositories.UserRepository

	// Closed on shutdown so SSE streams end at once. See BeginShutdown.
	shutdown     chan struct{}
	shutdownOnce sync.Once
}

type authContext struct {
	UserID string
	Role   string
	token  string
}

func NewDashboardHandler(authService *services.AuthService, securityService *services.SecurityService, userRepo *repositories.UserRepository, emailService *services.EmailService) *DashboardHandler {
	return &DashboardHandler{
		authService:     authService,
		securityService: securityService,
		emailService:    emailService,
		userRepo:        userRepo,
		shutdown:        make(chan struct{}),
	}
}

// BeginShutdown ends every open SSE stream, which would otherwise never go
// idle and eat the drain window. Ordinary requests still finish (RUN-02).
func (h *DashboardHandler) BeginShutdown() {
	h.shutdownOnce.Do(func() { close(h.shutdown) })
}

// generateFirstLoginSecret backs the first-login marker. Only the marker's
// existence matters, but it is random so the row cannot be planted (WO-86).
func generateFirstLoginSecret() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// tempPasswordAlphabet omits I, l, 1, O and 0 — passwords get read aloud.
const tempPasswordAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789!@#$%"

func generateTempPassword() (string, error) {
	return utils.RandomString(12, tempPasswordAlphabet)
}

// generateNumericCode issues the password-change code, uniform per digit (WO-65).
func generateNumericCode(length int) (string, error) {
	if length <= 0 {
		return "", errors.New("invalid code length")
	}
	return utils.RandomString(length, "0123456789")
}

func validateStrongPassword(newPass string) error {
	if len(newPass) < 8 {
		return errors.New("password must be at least 8 characters")
	}

	hasUpper, hasLower, hasDigit := false, false, false
	for _, c := range newPass {
		switch {
		case 'A' <= c && c <= 'Z':
			hasUpper = true
		case 'a' <= c && c <= 'z':
			hasLower = true
		case '0' <= c && c <= '9':
			hasDigit = true
		}
	}

	if !hasUpper || !hasLower || !hasDigit {
		return errors.New("password must contain uppercase, lowercase, and numbers")
	}

	return nil
}

func summarizeEmailDeliveryError(err error) string {
	if err == nil {
		return "unknown error"
	}

	msg := strings.TrimSpace(strings.ReplaceAll(err.Error(), "\n", " ")) // rule2b:third-party — Brevo's text is all it sends
	lower := strings.ToLower(msg)

	switch {
	case strings.Contains(lower, "status 401") || strings.Contains(lower, "status 403") || strings.Contains(lower, "invalid api key"):
		return "Brevo authentication failed (check BREVO_API_KEY)"
	case strings.Contains(lower, "status 429") || strings.Contains(lower, "quota") || strings.Contains(lower, "rate limit"):
		return "Brevo rate limit or sending quota reached"
	case strings.Contains(lower, "timeout") || strings.Contains(lower, "i/o timeout") || strings.Contains(lower, "deadline exceeded"):
		return "Brevo API request timed out"
	case strings.Contains(lower, "status 400") || strings.Contains(lower, "status 422"):
		return "Brevo rejected the email payload (check EMAIL_FROM and recipient addresses)"
	case strings.Contains(lower, "status 5"):
		return "Brevo service is temporarily unavailable"
	case strings.Contains(lower, "not configured"):
		return "Email service is not configured"
	default:
		if len(msg) > 160 {
			return msg[:160] + "..."
		}
		if msg == "" {
			return "unknown error"
		}
		return msg
	}
}

func (h *DashboardHandler) MemberDashboard(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "MEMBER")
	if !ok {
		return
	}

	data, err := h.userRepo.GetMemberDashboardData(r.Context(), auth.UserID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "DASHBOARD_FETCH_FAILED", "Failed to load dashboard data")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) Notifications(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireAuthenticated(w, r)
	if !ok {
		return
	}

	if r.Method == http.MethodPatch {
		var req struct {
			NotificationID string `json:"notificationId"`
			MarkAll        bool   `json:"markAll"`
		}
		if err := utils.ParseJSON(r, &req); err != nil {
			utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
			return
		}
		if req.MarkAll {
			if err := h.userRepo.MarkAllNotificationsRead(r.Context(), auth.UserID, auth.Role); err != nil {
				utils.Error(w, http.StatusInternalServerError, "NOTIFICATION_UPDATE_FAILED", "Failed to update notifications")
				return
			}
			utils.Success(w, http.StatusOK, nil)
			return
		}
		if strings.TrimSpace(req.NotificationID) == "" {
			utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "notificationId is required")
			return
		}
		if err := h.userRepo.MarkNotificationRead(r.Context(), auth.UserID, auth.Role, req.NotificationID); err != nil {
			utils.Error(w, http.StatusInternalServerError, "NOTIFICATION_UPDATE_FAILED", "Failed to update notification")
			return
		}
		utils.Success(w, http.StatusOK, nil)
		return
	}

	data, err := h.userRepo.GetNotifications(r.Context(), auth.UserID, auth.Role)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "NOTIFICATION_FETCH_FAILED", "Failed to load notifications")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) MemberDeposits(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "MEMBER")
	if !ok {
		return
	}
	data, err := h.userRepo.GetMemberDeposits(r.Context(), auth.UserID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "MEMBER_DEPOSITS_FETCH_FAILED", "Failed to load member deposits")
		return
	}
	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) MemberTransactions(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "MEMBER")
	if !ok {
		return
	}
	data, err := h.userRepo.GetMemberTransactions(r.Context(), auth.UserID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "MEMBER_TRANSACTIONS_FETCH_FAILED", "Failed to load member transactions")
		return
	}
	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) MemberLoans(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "MEMBER")
	if !ok {
		return
	}
	data, err := h.userRepo.GetMemberLoans(r.Context(), auth.UserID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "MEMBER_LOANS_FETCH_FAILED", "Failed to load member loans")
		return
	}
	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) MemberCreateDepositRequest(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "MEMBER")
	if !ok {
		return
	}

	var req struct {
		Amount         int64  `json:"amount"`
		BkashReference string `json:"bkashReference"`
		Notes          string `json:"notes"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	if req.Amount <= 0 {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Amount must be greater than 0")
		return
	}
	if req.Amount > utils.MaxDepositAmount {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Amount exceeds maximum allowed")
		return
	}
	if strings.TrimSpace(req.BkashReference) == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "bKash reference is required")
		return
	}

	requestID, err := h.userRepo.CreateMemberDepositRequest(r.Context(), auth.UserID, req.Amount, req.BkashReference, req.Notes)
	if err != nil {
		switch {
		case errors.Is(err, repositories.ErrMemberNotFound):
			utils.Error(w, http.StatusNotFound, "MEMBER_NOT_FOUND", "Member not found")
		case errors.Is(err, repositories.ErrMemberNotActive):
			utils.Error(w, http.StatusBadRequest, "MEMBER_NOT_ACTIVE", "Member account is not active")
		case errors.Is(err, repositories.ErrBkashReferenceRequired):
			utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "bKash reference is required")
		case errors.Is(err, repositories.ErrDuplicatePendingRequest):
			utils.Error(w, http.StatusConflict, "DUPLICATE_REQUEST", "A similar deposit request is already pending")
		default:
			utils.Error(w, http.StatusInternalServerError, "REQUEST_CREATE_FAILED", "Failed to submit deposit request")
		}
		return
	}

	utils.Success(w, http.StatusOK, map[string]interface{}{
		"message":   "Deposit request submitted successfully",
		"requestId": requestID,
	})
}

func (h *DashboardHandler) MemberCreateLoanRepaymentRequest(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "MEMBER")
	if !ok {
		return
	}

	var req struct {
		LoanID         string `json:"loanId"`
		Amount         int64  `json:"amount"`
		BkashReference string `json:"bkashReference"`
		Notes          string `json:"notes"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	if strings.TrimSpace(req.LoanID) == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "loanId is required")
		return
	}
	if req.Amount <= 0 {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Amount must be greater than 0")
		return
	}
	if req.Amount > utils.MaxLoanPaymentAmount {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Amount exceeds maximum allowed")
		return
	}
	if strings.TrimSpace(req.BkashReference) == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "bKash reference is required")
		return
	}

	requestID, err := h.userRepo.CreateMemberLoanRepaymentRequest(r.Context(), auth.UserID, req.LoanID, req.Amount, req.BkashReference, req.Notes)
	if err != nil {
		switch {
		case errors.Is(err, repositories.ErrMemberNotFound):
			utils.Error(w, http.StatusNotFound, "MEMBER_NOT_FOUND", "Member not found")
		case errors.Is(err, repositories.ErrLoanNotFound):
			utils.Error(w, http.StatusNotFound, "LOAN_NOT_FOUND", "Loan not found")
		case errors.Is(err, repositories.ErrMemberNotActive):
			utils.Error(w, http.StatusBadRequest, "MEMBER_NOT_ACTIVE", "Member account is not active")
		case errors.Is(err, repositories.ErrLoanNotActive):
			utils.Error(w, http.StatusBadRequest, "LOAN_NOT_ACTIVE", "Loan is not active")
		case errors.Is(err, repositories.ErrRepaymentExceedsBalance):
			utils.Error(w, http.StatusBadRequest, "EXCEEDS_REMAINING", "Amount exceeds remaining loan balance")
		case errors.Is(err, repositories.ErrBkashReferenceRequired):
			utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "bKash reference is required")
		case errors.Is(err, repositories.ErrDuplicatePendingRequest):
			utils.Error(w, http.StatusConflict, "DUPLICATE_REQUEST", "A similar loan repayment request is already pending")
		default:
			utils.Error(w, http.StatusInternalServerError, "REQUEST_CREATE_FAILED", "Failed to submit loan repayment request")
		}
		return
	}

	utils.Success(w, http.StatusOK, map[string]interface{}{
		"message":   "Loan repayment request submitted successfully",
		"requestId": requestID,
	})
}

func (h *DashboardHandler) MemberProfile(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "MEMBER")
	if !ok {
		return
	}
	data, err := h.userRepo.GetMemberProfile(r.Context(), auth.UserID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "MEMBER_PROFILE_FETCH_FAILED", "Failed to load member profile")
		return
	}
	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) WorkerDashboard(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}
	data, err := h.userRepo.GetWorkerDashboard(r.Context())
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "WORKER_DASHBOARD_FETCH_FAILED", "Failed to load worker dashboard")
		return
	}
	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) WorkerMembers(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}
	data, err := h.userRepo.GetMembersList(r.Context(), false)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "WORKER_MEMBERS_FETCH_FAILED", "Failed to load worker members")
		return
	}
	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) AdminDashboard(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}
	data, err := h.userRepo.GetAdminDashboard(r.Context())
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "ADMIN_DASHBOARD_FETCH_FAILED", "Failed to load admin dashboard")
		return
	}
	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) AdminMembers(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}
	data, err := h.userRepo.GetMembersList(r.Context(), false)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "ADMIN_MEMBERS_FETCH_FAILED", "Failed to load members")
		return
	}
	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) AdminWorkers(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}
	data, err := h.userRepo.GetMembersList(r.Context(), true)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "ADMIN_WORKERS_FETCH_FAILED", "Failed to load workers")
		return
	}
	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) SendWorkerWelcomeEmail(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}

	var req struct {
		Email             string `json:"email"`
		Name              string `json:"name"`
		Role              string `json:"role"`
		Phone             string `json:"phone"`
		TemporaryPassword string `json:"temporaryPassword"`
		Locale            string `json:"locale"`
	}

	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	if strings.TrimSpace(req.Email) == "" || strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.TemporaryPassword) == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "email, name and temporaryPassword are required")
		return
	}

	role := strings.ToUpper(strings.TrimSpace(req.Role))
	if role != "ADMIN" && role != "WORKER" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "role must be ADMIN or WORKER")
		return
	}

	// Validate the request before reporting a missing mail service (TEST-18).
	if h.emailService == nil || !h.emailService.IsConfigured() {
		utils.Error(w, http.StatusServiceUnavailable, "EMAIL_NOT_CONFIGURED", "Email service is not configured. Set BREVO_API_KEY and EMAIL_FROM on backend deployment")
		return
	}

	if err := h.emailService.SendStaffWelcomeEmail(r.Context(), req.Email, req.Name, role, req.Phone, req.TemporaryPassword, req.Locale); err != nil {
		slog.Error("staff welcome email failed", "role", role, "error", err)
		utils.Error(w, http.StatusInternalServerError, "EMAIL_SEND_FAILED", summarizeEmailDeliveryError(err))
		return
	}

	utils.Success(w, http.StatusOK, map[string]interface{}{
		"message": "Staff welcome email sent successfully",
	})
}

// authFromRequest resolves the caller from the Authorization header only —
// never the query string, which leaks into logs (SEC-05). SSE uses a ticket.
func (h *DashboardHandler) authFromRequest(r *http.Request) (*authContext, error) {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if authHeader == "" || !strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
		return nil, errors.New("missing bearer token")
	}

	tokenString := strings.TrimSpace(authHeader[7:])
	// ValidateToken (not Parse): revoked tokens must stop here (SEC-01).
	claims, err := h.authService.ValidateToken(r.Context(), tokenString)
	if err != nil {
		return nil, err
	}

	subValue, ok := claims["sub"]
	if !ok {
		return nil, errors.New("missing sub claim")
	}

	userID, ok := subValue.(string)
	if !ok || strings.TrimSpace(userID) == "" {
		return nil, errors.New("invalid sub claim")
	}

	roleValue, ok := claims["role"]
	if !ok {
		return nil, errors.New("missing role claim")
	}
	role, ok := roleValue.(string)
	if !ok || strings.TrimSpace(role) == "" {
		return nil, errors.New("invalid role claim")
	}
	role = strings.ToUpper(strings.TrimSpace(role))

	auth, err := h.verifyActiveRole(r.Context(), userID, role)
	if err != nil {
		return nil, err
	}
	auth.token = tokenString
	return auth, nil
}

// verifyActiveRole confirms the account is still ACTIVE and, when the caller
// carried a role claim, that the claim still matches the database.
func (h *DashboardHandler) verifyActiveRole(ctx context.Context, userID string, claimedRole string) (*authContext, error) {
	dbRole, dbStatus, err := h.userRepo.GetUserRoleStatus(ctx, userID)
	if err != nil {
		return nil, err
	}
	if dbStatus != "ACTIVE" {
		return nil, errors.New("user not active")
	}
	if claimedRole != "" && dbRole != claimedRole {
		return nil, errors.New("role mismatch")
	}

	// Tells the access log who the caller is (RUN-04).
	appmw.SetRequestUserID(ctx, userID)

	return &authContext{
		UserID: userID,
		Role:   dbRole,
	}, nil
}

func (h *DashboardHandler) userIDFromRequest(r *http.Request) (string, error) {
	auth, err := h.authFromRequest(r)
	if err != nil {
		return "", err
	}
	return auth.UserID, nil
}

func (h *DashboardHandler) requireAuthenticated(w http.ResponseWriter, r *http.Request) (*authContext, bool) {
	auth, err := h.authFromRequest(r)
	if err != nil {
		utils.Error(w, http.StatusUnauthorized, "AUTH_INVALID_TOKEN", "Invalid or missing token")
		return nil, false
	}
	return auth, true
}

func (h *DashboardHandler) requireRoles(w http.ResponseWriter, r *http.Request, roles ...string) (*authContext, bool) {
	auth, ok := h.requireAuthenticated(w, r)
	if !ok {
		return nil, false
	}

	allowed := make(map[string]struct{}, len(roles))
	for _, role := range roles {
		allowed[strings.ToUpper(strings.TrimSpace(role))] = struct{}{}
	}
	if _, exists := allowed[auth.Role]; !exists {
		utils.Error(w, http.StatusForbidden, "AUTH_FORBIDDEN", "Insufficient permissions")
		return nil, false
	}
	return auth, true
}

// RequireRoles is the router-level form of requireRoles (SEC-02).
func (h *DashboardHandler) RequireRoles(roles ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := h.requireRoles(w, r, roles...); !ok {
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (h *DashboardHandler) UserInfo(w http.ResponseWriter, r *http.Request) {
	userID, err := h.userIDFromRequest(r)
	if err != nil {
		utils.Error(w, http.StatusUnauthorized, "AUTH_INVALID_TOKEN", "Invalid or missing token")
		return
	}

	data, err := h.userRepo.GetUserInfo(r.Context(), userID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "USER_INFO_FETCH_FAILED", "Failed to load user info")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) UpdateMemberStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}

	var req struct {
		// users.id, not the account number; wire name kept for compatibility.
		MemberID string `json:"memberId"`
		Status   string `json:"status"`
		Reason   string `json:"reason"`
	}

	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	validStatuses := map[string]bool{"ACTIVE": true, "SUSPENDED": true, "PENDING": true, "INACTIVE": true}
	if !validStatuses[req.Status] {
		utils.Error(w, http.StatusBadRequest, "INVALID_STATUS", "Invalid status value")
		return
	}

	if err := h.userRepo.UpdateUserStatus(r.Context(), req.MemberID, req.Status, req.Reason); err != nil {
		utils.Error(w, http.StatusInternalServerError, "UPDATE_FAILED", "Failed to update member status")
		return
	}

	utils.Success(w, http.StatusOK, map[string]string{"message": "Member status updated successfully"})
}

// ==================== ADMIN APPROVAL HANDLERS ====================

func (h *DashboardHandler) AdminApprovals(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}
	includeAdminDecisions := auth.Role == "ADMIN" || auth.Role == "SUPER_ADMIN"
	data, err := h.userRepo.GetPendingApprovals(r.Context(), includeAdminDecisions)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "APPROVALS_FETCH_FAILED", "Failed to load approvals")
		return
	}
	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) ApproveRegistration(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}
	userID := auth.UserID

	var req struct {
		UserID string `json:"userId"`
		Notes  string `json:"notes"`
		Locale string `json:"locale"`
		// Optional: a foundation without branches must still admit members.
		BranchID string `json:"branchId"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}
	if strings.TrimSpace(req.UserID) == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "userId is required")
		return
	}

	candidate, err := h.userRepo.GetRegistrationApprovalCandidate(r.Context(), req.UserID)
	if err != nil {
		utils.Error(w, http.StatusNotFound, "MEMBER_NOT_FOUND", "Member not found")
		return
	}

	tempPassword, err := generateTempPassword()
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "TEMP_PASSWORD_GENERATION_FAILED", "Failed to generate temporary password")
		return
	}

	passwordHashBytes, err := bcrypt.GenerateFromPassword([]byte(tempPassword), bcrypt.DefaultCost)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "PASSWORD_HASH_FAILED", "Failed to prepare credentials")
		return
	}

	firstLoginToken, err := generateFirstLoginSecret()
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "TOKEN_GENERATION_FAILED", "Failed to prepare first-login token")
		return
	}

	// The account number is allocated by the approval, so it comes from here,
	// not from `candidate`.
	accountNo, err := h.userRepo.ApproveRegistration(r.Context(), req.UserID, userID, req.Notes, string(passwordHashBytes), firstLoginToken, req.BranchID)
	if err != nil {
		// A stale branch pick is an answer, not a fault (rule 2b).
		if errors.Is(err, repositories.ErrBranchNotAssignable) {
			utils.Error(w, http.StatusBadRequest, "BRANCH_NOT_AVAILABLE", "That office is not available. Refresh and choose another.")
			return
		}
		slog.Error("approve registration failed", "userId", req.UserID, "error", err)
		utils.Error(w, http.StatusInternalServerError, "APPROVE_FAILED", "Failed to approve registration")
		return
	}

	// The applicant's language; the admin's req.Locale only as a fallback.
	emailLocale := strings.TrimSpace(candidate.PreferredLocale)
	if emailLocale == "" {
		emailLocale = req.Locale
	}

	emailDelivered := false
	deliveryError := ""
	emailAddress := strings.TrimSpace(candidate.Email)
	if h.emailService == nil || !h.emailService.IsConfigured() {
		deliveryError = "Email service is not configured"
	} else if emailAddress == "" {
		deliveryError = "Member email is not available"
	} else if err := h.emailService.SendMemberApprovalEmail(r.Context(), emailAddress, candidate.NameEn, accountNo, candidate.Phone, tempPassword, emailLocale); err != nil {
		slog.Error("member approval email failed", "userId", req.UserID, "error", err)
		deliveryError = summarizeEmailDeliveryError(err)
	} else {
		emailDelivered = true
	}

	utils.Success(w, http.StatusOK, map[string]interface{}{
		"message":        "Registration approved successfully",
		"emailDelivered": emailDelivered,
		"deliveryError":  deliveryError,
		// The temporary password is deliberately NOT returned: a credential on
		// a shared office screen. Members without email get one through the
		// staff-assisted reset (ADR-036).
		"accountNo": accountNo,
	})
}

func (h *DashboardHandler) RejectRegistration(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}
	userID := auth.UserID

	var req struct {
		UserID     string `json:"userId"`
		ReasonCode string `json:"reasonCode"`
		ReasonNote string `json:"reasonNote"`
		Locale     string `json:"locale"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}
	if strings.TrimSpace(req.UserID) == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "userId is required")
		return
	}

	// A reason code from the admin's picker is required (FR-05).
	reasonCode := strings.ToUpper(strings.TrimSpace(req.ReasonCode))
	if !isRejectionReasonCode(reasonCode) {
		utils.Error(w, http.StatusBadRequest, "INVALID_REJECTION_REASON",
			"A rejection reason is required")
		return
	}

	reasonNote := strings.TrimSpace(req.ReasonNote)
	if len([]rune(reasonNote)) > rejectionNoteMaxLength {
		utils.Error(w, http.StatusBadRequest, "REJECTION_NOTE_TOO_LONG",
			fmt.Sprintf("The note must be %d characters or fewer", rejectionNoteMaxLength))
		return
	}
	if reasonCode == rejectionReasonOther && reasonNote == "" {
		utils.Error(w, http.StatusBadRequest, "REJECTION_NOTE_REQUIRED",
			"Describe the reason when choosing Other")
		return
	}

	applicant, err := h.userRepo.RejectRegistration(r.Context(), req.UserID, userID, reasonCode, reasonNote)
	if err != nil {
		// Already decided by someone else: an answer, not a fault (rule 2b).
		if errors.Is(err, repositories.ErrRegistrationNotPending) {
			utils.Error(w, http.StatusConflict, "REGISTRATION_NOT_PENDING",
				"This application is no longer pending — it may already have been decided")
			return
		}
		slog.Error("reject registration failed", "userId", req.UserID, "error", err)
		utils.Error(w, http.StatusInternalServerError, "REJECT_FAILED", "Failed to reject registration")
		return
	}

	// The applicant's language; the admin's only as a fallback.
	locale := strings.TrimSpace(applicant.Locale)
	if locale == "" {
		locale = req.Locale
	}

	// Delivery is reported, never fatal — the admin must phone instead.
	emailDelivered := false
	deliveryError := ""
	switch {
	case h.emailService == nil || !h.emailService.IsConfigured():
		deliveryError = "Email service is not configured"
	case strings.TrimSpace(applicant.Email) == "":
		deliveryError = "Applicant has no email address on file"
	default:
		if err := h.emailService.SendMemberRejectionEmail(
			r.Context(), applicant.Email, applicant.NameEn, reasonCode, reasonNote, locale,
		); err != nil {
			slog.Error("member rejection email failed", "userId", req.UserID, "error", err)
			deliveryError = summarizeEmailDeliveryError(err)
		} else {
			emailDelivered = true
		}
	}

	utils.Success(w, http.StatusOK, map[string]interface{}{
		"message":        "Registration rejected successfully",
		"emailDelivered": emailDelivered,
		"deliveryError":  deliveryError,
	})
}

// Rejection reason codes; must match apps/web/lib/rejection-reasons.ts
// (rejection-reasons.test.ts).
const rejectionReasonOther = "OTHER"

const rejectionNoteMaxLength = 400

var rejectionReasonCodes = map[string]bool{
	"INCOMPLETE_DOCUMENTS":  true,
	"UNCLEAR_DOCUMENTS":     true,
	"IDENTITY_MISMATCH":     true,
	"DUPLICATE_APPLICATION": true,
	"OUTSIDE_SERVICE_AREA":  true,
	"BELOW_MINIMUM_AGE":     true,
	"COULD_NOT_VERIFY":      true,
	rejectionReasonOther:    true,
}

func isRejectionReasonCode(code string) bool {
	return rejectionReasonCodes[code]
}

func (h *DashboardHandler) ApproveLoan(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}

	var req struct {
		LoanID string `json:"loanId"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}
	if strings.TrimSpace(req.LoanID) == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "loanId is required")
		return
	}

	if err := h.userRepo.ApproveLoan(r.Context(), req.LoanID, auth.UserID); err != nil {
		switch {
		case errors.Is(err, repositories.ErrLoanNotPending):
			utils.Error(w, http.StatusBadRequest, "LOAN_NOT_PENDING", "Only pending loans can be approved")
		case errors.Is(err, repositories.ErrLoanNotFound):
			utils.Error(w, http.StatusNotFound, "LOAN_NOT_FOUND", "Loan request not found")
		default:
			utils.Error(w, http.StatusInternalServerError, "APPROVE_FAILED", "Failed to approve loan")
		}
		return
	}

	utils.Success(w, http.StatusOK, map[string]string{"message": "Loan approved successfully"})
}

func (h *DashboardHandler) RejectLoan(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}

	var req struct {
		LoanID string `json:"loanId"`
		Reason string `json:"reason"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}
	if strings.TrimSpace(req.LoanID) == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "loanId is required")
		return
	}

	if err := h.userRepo.RejectLoan(r.Context(), req.LoanID, auth.UserID, req.Reason); err != nil {
		switch {
		case errors.Is(err, repositories.ErrLoanNotPending):
			utils.Error(w, http.StatusBadRequest, "LOAN_NOT_PENDING", "Only pending loans can be rejected")
		case errors.Is(err, repositories.ErrLoanNotFound):
			utils.Error(w, http.StatusNotFound, "LOAN_NOT_FOUND", "Loan request not found")
		default:
			utils.Error(w, http.StatusInternalServerError, "REJECT_FAILED", "Failed to reject loan")
		}
		return
	}

	utils.Success(w, http.StatusOK, map[string]string{"message": "Loan rejected successfully"})
}

func (h *DashboardHandler) ApproveWithdrawal(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}
	userID := auth.UserID

	var req struct {
		RequestID     string `json:"requestId"`
		TransactionID string `json:"transactionId"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}
	requestID := strings.TrimSpace(req.RequestID)
	if requestID == "" {
		requestID = strings.TrimSpace(req.TransactionID)
	}
	if requestID == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "requestId is required")
		return
	}

	if err := h.userRepo.ApproveWithdrawal(r.Context(), requestID, userID); err != nil {
		switch {
		case errors.Is(err, repositories.ErrRequestNotFound):
			utils.Error(w, http.StatusNotFound, "TRANSACTION_NOT_FOUND", "Transaction request not found")
		case errors.Is(err, repositories.ErrRequestNotPending),
			errors.Is(err, repositories.ErrLoanNotFound),
			errors.Is(err, repositories.ErrLoanNotActive),
			errors.Is(err, repositories.ErrRepaymentExceedsBalance),
			errors.Is(err, repositories.ErrMissingLoanReference),
			errors.Is(err, repositories.ErrUnsupportedRequestType):
			utils.Error(w, http.StatusBadRequest, "INVALID_TRANSACTION_STATE", err.Error())
		default:
			slog.Error("approve withdrawal failed", "requestId", requestID, "error", err)
			utils.Error(w, http.StatusInternalServerError, "APPROVE_WITHDRAWAL_FAILED", "Failed to approve withdrawal")
		}
		return
	}

	utils.Success(w, http.StatusOK, map[string]string{"message": "Withdrawal approved successfully"})
}

func (h *DashboardHandler) RejectWithdrawal(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}
	userID := auth.UserID

	var req struct {
		RequestID     string `json:"requestId"`
		TransactionID string `json:"transactionId"`
		Reason        string `json:"reason"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}
	requestID := strings.TrimSpace(req.RequestID)
	if requestID == "" {
		requestID = strings.TrimSpace(req.TransactionID)
	}
	if requestID == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "requestId is required")
		return
	}

	if err := h.userRepo.RejectWithdrawal(r.Context(), requestID, userID, req.Reason); err != nil {
		switch {
		case errors.Is(err, repositories.ErrRequestNotFound):
			utils.Error(w, http.StatusNotFound, "TRANSACTION_NOT_FOUND", "Transaction request not found")
		case errors.Is(err, repositories.ErrRequestNotPending):
			utils.Error(w, http.StatusBadRequest, "INVALID_TRANSACTION_STATE", err.Error())
		case errors.Is(err, repositories.ErrUnsupportedRequestType):
			utils.Error(w, http.StatusBadRequest, "INVALID_TRANSACTION_STATE", err.Error())
		default:
			utils.Error(w, http.StatusInternalServerError, "REJECT_WITHDRAWAL_FAILED", "Failed to reject withdrawal")
		}
		return
	}

	utils.Success(w, http.StatusOK, map[string]string{"message": "Withdrawal rejected successfully"})
}

// ==================== ADMIN DEPOSITS HANDLERS ====================

func (h *DashboardHandler) AdminDeposits(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}

	filters := map[string]interface{}{
		"type": r.URL.Query().Get("type"),
		// "all" widens savings movements to every posting type.
		"types":  r.URL.Query().Get("types"),
		"search": r.URL.Query().Get("search"),
		"page":   r.URL.Query().Get("page"),
		"limit":  r.URL.Query().Get("limit"),
	}

	data, err := h.userRepo.GetAllDeposits(r.Context(), filters)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "DEPOSITS_FETCH_FAILED", "Failed to load deposits")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

// ==================== ADMIN LOANS HANDLERS ====================

func (h *DashboardHandler) AdminLoans(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}

	filters := map[string]interface{}{
		"status": r.URL.Query().Get("status"),
		"search": r.URL.Query().Get("search"),
		"page":   r.URL.Query().Get("page"),
		"limit":  r.URL.Query().Get("limit"),
	}

	data, err := h.userRepo.GetAllLoans(r.Context(), filters)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "LOANS_FETCH_FAILED", "Failed to load loans")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) AdminLoanDetail(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}

	loanID := r.URL.Query().Get("id")
	if loanID == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Loan ID required")
		return
	}

	data, err := h.userRepo.GetLoanDetail(r.Context(), loanID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "LOAN_DETAIL_FETCH_FAILED", "Failed to load loan detail")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) MarkLoanDefaulted(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}
	userID := auth.UserID

	var req struct {
		LoanID string `json:"loanId"`
		Notes  string `json:"notes"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	if err := h.userRepo.MarkLoanDefaulted(r.Context(), req.LoanID, userID, req.Notes); err != nil {
		switch {
		case errors.Is(err, repositories.ErrLoanIDRequired):
			utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "loanId is required")
		case errors.Is(err, repositories.ErrLoanNotFound):
			utils.Error(w, http.StatusNotFound, "LOAN_NOT_FOUND", "No loan with that id")
		case errors.Is(err, repositories.ErrLoanNotDefaultable):
			// 409: usually a second click; re-running the waterfall took money twice.
			utils.Error(w, http.StatusConflict, "LOAN_NOT_DEFAULTABLE", err.Error())
		default:
			slog.Error("mark loan defaulted failed", "loanId", req.LoanID, "error", err)
			utils.Error(w, http.StatusInternalServerError, "MARK_DEFAULT_FAILED", "Failed to mark loan as defaulted")
		}
		return
	}

	utils.Success(w, http.StatusOK, map[string]string{"message": "Loan marked as defaulted and recovery processed"})
}

// ==================== ADMIN DONATIONS HANDLERS ====================

func (h *DashboardHandler) AdminDonations(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "ADMIN", "SUPER_ADMIN", "WORKER"); !ok {
		return
	}

	data, err := h.userRepo.GetDonations(r.Context())
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "DONATIONS_FETCH_FAILED", "Failed to load donations")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) RecordDonation(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "ADMIN", "SUPER_ADMIN", "WORKER")
	if !ok {
		return
	}

	var req struct {
		Amount    int64  `json:"amount"`
		DonorName string `json:"donorName"`
		Notes     string `json:"notes"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}
	if req.Amount <= 0 {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Amount must be greater than 0")
		return
	}
	if req.Amount > utils.MaxDonationAmount {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Donation amount exceeds maximum allowed")
		return
	}

	receiptNumber, err := h.userRepo.RecordDonation(r.Context(), auth.UserID, req.Amount, strings.TrimSpace(req.DonorName), strings.TrimSpace(req.Notes))
	if err != nil {
		if errors.Is(err, repositories.ErrDonationPoolMissing) {
			// A deployment fault, not the caller's.
			utils.Error(w, http.StatusServiceUnavailable, "DONATION_POOL_MISSING", err.Error())
			return
		}
		slog.Error("record donation failed", "error", err)
		utils.Error(w, http.StatusInternalServerError, "RECORD_DONATION_FAILED", "Failed to record donation")
		return
	}

	utils.Success(w, http.StatusOK, map[string]string{"message": "Donation recorded successfully", "receiptNumber": receiptNumber})
}

// ==================== ADMIN REPORTS HANDLERS ====================

func (h *DashboardHandler) MonthlyReport(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}

	year := 2024
	month := 1

	if yearStr := r.URL.Query().Get("year"); yearStr != "" {
		if y, err := strconv.Atoi(yearStr); err == nil {
			year = y
		}
	}

	if monthStr := r.URL.Query().Get("month"); monthStr != "" {
		if m, err := strconv.Atoi(monthStr); err == nil {
			month = m
		}
	}

	data, err := h.userRepo.GetMonthlyReport(r.Context(), year, month)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "REPORT_FETCH_FAILED", "Failed to load monthly report")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) YearlyReport(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}

	year := 2024

	if yearStr := r.URL.Query().Get("year"); yearStr != "" {
		if y, err := strconv.Atoi(yearStr); err == nil {
			year = y
		}
	}

	data, err := h.userRepo.GetYearlyReport(r.Context(), year)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "REPORT_FETCH_FAILED", "Failed to load yearly report")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) LoanPerformanceReport(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}

	data, err := h.userRepo.GetLoanPerformanceReport(r.Context())
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "REPORT_FETCH_FAILED", "Failed to load loan performance report")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

// ==================== ADMIN PROFILE HANDLERS ====================

func (h *DashboardHandler) AdminProfile(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}

	data, err := h.userRepo.GetAdminProfile(r.Context(), auth.UserID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "PROFILE_FETCH_FAILED", "Failed to load admin profile")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireAuthenticated(w, r)
	if !ok {
		return
	}

	var req map[string]interface{}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	if err := h.userRepo.UpdateProfile(r.Context(), auth.UserID, req); err != nil {
		// Fixable by the caller, so not a 500 (TEST-15).
		if errors.Is(err, repositories.ErrDuplicateContact) {
			utils.Error(w, http.StatusConflict, "CONTACT_ALREADY_IN_USE",
				"That phone number or email address is already registered to another account")
			return
		}
		utils.Error(w, http.StatusInternalServerError, "UPDATE_PROFILE_FAILED", "Failed to update profile")
		return
	}

	utils.Success(w, http.StatusOK, map[string]string{"message": "Profile updated successfully"})
}

func (h *DashboardHandler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireAuthenticated(w, r)
	if !ok {
		return
	}

	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}
	if strings.TrimSpace(req.CurrentPassword) == "" || strings.TrimSpace(req.NewPassword) == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "currentPassword and newPassword are required")
		return
	}
	if err := validateStrongPassword(req.NewPassword); err != nil {
		utils.Error(w, http.StatusBadRequest, "WEAK_PASSWORD", err.Error())
		return
	}

	if err := h.userRepo.ChangePassword(r.Context(), auth.UserID, req.CurrentPassword, req.NewPassword); err != nil {
		if errors.Is(err, repositories.ErrCurrentPasswordIncorrect) {
			utils.Error(w, http.StatusUnauthorized, "AUTH_INVALID_CREDENTIALS", "Current password is incorrect")
			return
		}
		utils.Error(w, http.StatusInternalServerError, "PASSWORD_CHANGE_FAILED", "Failed to change password")
		return
	}

	// Revoke every session. Logged, not fatal: the password has already changed.
	if err := h.authService.InvalidateAllUserTokens(r.Context(), auth.UserID, "password_change"); err != nil {
		slog.Error("password changed but existing sessions were not revoked", "userId", auth.UserID, "error", err)
	}

	userIP := appmw.RequestClientIP(r)
	// Audit write failure is logged loudly rather than returned (rule 6).
	if err := h.securityService.CreateAuditLog(r.Context(), services.AuditLogEntry{
		Action:     "PASSWORD_CHANGE",
		EntityType: "USER",
		EntityID:   auth.UserID,
		UserID:     auth.UserID,
		UserIP:     userIP,
		UserAgent:  r.Header.Get("User-Agent"),
		Details:    "Password changed successfully",
	}); err != nil {
		slog.Error("failed to write PASSWORD_CHANGE audit log", "userId", auth.UserID, "error", err)
	}

	utils.Success(w, http.StatusOK, map[string]string{"message": "Password changed successfully"})
}

func (h *DashboardHandler) RequestPasswordChangeCode(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireAuthenticated(w, r)
	if !ok {
		return
	}

	if h.emailService == nil || !h.emailService.IsConfigured() {
		utils.Error(w, http.StatusServiceUnavailable, "EMAIL_NOT_CONFIGURED", "Email service is not configured. Set BREVO_API_KEY and EMAIL_FROM on backend deployment")
		return
	}

	var req struct {
		CurrentPassword string `json:"currentPassword"`
		Locale          string `json:"locale"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	currentPassword := strings.TrimSpace(req.CurrentPassword)
	if currentPassword == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "currentPassword is required")
		return
	}

	if err := h.userRepo.VerifyCurrentPassword(r.Context(), auth.UserID, currentPassword); err != nil {
		if errors.Is(err, repositories.ErrCurrentPasswordIncorrect) {
			utils.Error(w, http.StatusUnauthorized, "AUTH_INVALID_CREDENTIALS", "Current password is incorrect")
			return
		}
		utils.Error(w, http.StatusInternalServerError, "PASSWORD_CHANGE_FAILED", "Failed to verify current password")
		return
	}

	userInfo, err := h.userRepo.GetUserInfo(r.Context(), auth.UserID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "USER_FETCH_FAILED", "Failed to load user profile")
		return
	}

	email, _ := userInfo["email"].(string)
	phone, _ := userInfo["phone"].(string)
	nameEn, _ := userInfo["nameEn"].(string)
	email = strings.TrimSpace(email)
	phone = strings.TrimSpace(phone)
	nameEn = strings.TrimSpace(nameEn)
	if email == "" {
		utils.Error(w, http.StatusBadRequest, "EMAIL_REQUIRED", "No email is set on your account. Please contact admin support.")
		return
	}

	code, err := generateNumericCode(6)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Failed to generate verification code")
		return
	}

	// The user id is the scope, so equal codes cannot collide across members.
	scope := repositories.PasswordChangeScope(auth.UserID)
	if err := h.userRepo.DeleteResetTokensByScope(r.Context(), scope); err != nil {
		utils.Error(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Failed to prepare verification code")
		return
	}

	expiresAt := time.Now().Add(10 * time.Minute)
	if err := h.userRepo.CreateResetToken(r.Context(), scope, code, email, phone, expiresAt); err != nil {
		utils.Error(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Failed to store verification code")
		return
	}

	locale := strings.ToLower(strings.TrimSpace(req.Locale))
	if locale == "" {
		locale = "en"
	}

	if err := h.emailService.SendPasswordChangeVerificationCodeEmail(r.Context(), email, nameEn, code, locale); err != nil {
		_ = h.userRepo.DeleteResetTokensByScope(r.Context(), scope)
		summary := summarizeEmailDeliveryError(err)
		slog.Error("password change code email failed", "userId", auth.UserID, "reason", summary, "error", err)
		utils.Error(w, http.StatusServiceUnavailable, "EMAIL_DELIVERY_FAILED", "Failed to send verification code: "+summary)
		return
	}

	userIP := appmw.RequestClientIP(r)
	// Audit write failure is logged loudly rather than returned (rule 6).
	if err := h.securityService.CreateAuditLog(r.Context(), services.AuditLogEntry{
		Action:     "PASSWORD_CHANGE_CODE_SENT",
		EntityType: "USER",
		EntityID:   auth.UserID,
		UserID:     auth.UserID,
		UserIP:     userIP,
		UserAgent:  r.Header.Get("User-Agent"),
		Details:    "Password change verification code sent by email",
	}); err != nil {
		slog.Error("failed to write PASSWORD_CHANGE_CODE_SENT audit log", "userId", auth.UserID, "error", err)
	}

	utils.Success(w, http.StatusOK, map[string]interface{}{
		"message":          "Verification code sent to your email",
		"expiresInSeconds": 600,
	})
}

func (h *DashboardHandler) VerifyPasswordChangeCode(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireAuthenticated(w, r)
	if !ok {
		return
	}

	var req struct {
		VerificationCode string `json:"verificationCode"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	verificationCode := strings.TrimSpace(req.VerificationCode)
	if len(verificationCode) != 6 {
		utils.Error(w, http.StatusBadRequest, "INVALID_VERIFICATION_CODE", "Verification code must be 6 digits")
		return
	}
	for _, c := range verificationCode {
		if c < '0' || c > '9' {
			utils.Error(w, http.StatusBadRequest, "INVALID_VERIFICATION_CODE", "Verification code must contain only digits")
			return
		}
	}

	if _, err := h.userRepo.GetResetToken(r.Context(), repositories.PasswordChangeScope(auth.UserID), verificationCode); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_VERIFICATION_CODE", "Invalid or expired verification code")
		return
	}

	utils.Success(w, http.StatusOK, map[string]interface{}{
		"message": "Verification code verified",
	})
}

func (h *DashboardHandler) ConfirmPasswordChangeWithCode(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireAuthenticated(w, r)
	if !ok {
		return
	}

	var req struct {
		CurrentPassword  string `json:"currentPassword"`
		NewPassword      string `json:"newPassword"`
		VerificationCode string `json:"verificationCode"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	currentPassword := strings.TrimSpace(req.CurrentPassword)
	newPassword := strings.TrimSpace(req.NewPassword)
	verificationCode := strings.TrimSpace(req.VerificationCode)
	if currentPassword == "" || newPassword == "" || verificationCode == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "currentPassword, newPassword, and verificationCode are required")
		return
	}
	if len(verificationCode) != 6 {
		utils.Error(w, http.StatusBadRequest, "INVALID_VERIFICATION_CODE", "Verification code must be 6 digits")
		return
	}
	for _, c := range verificationCode {
		if c < '0' || c > '9' {
			utils.Error(w, http.StatusBadRequest, "INVALID_VERIFICATION_CODE", "Verification code must contain only digits")
			return
		}
	}
	if currentPassword == newPassword {
		utils.Error(w, http.StatusBadRequest, "WEAK_PASSWORD", "New password must be different from current password")
		return
	}
	if err := validateStrongPassword(newPassword); err != nil {
		utils.Error(w, http.StatusBadRequest, "WEAK_PASSWORD", err.Error())
		return
	}

	scope := repositories.PasswordChangeScope(auth.UserID)
	resetToken, err := h.userRepo.GetResetToken(r.Context(), scope, verificationCode)
	if err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_VERIFICATION_CODE", "Invalid or expired verification code")
		return
	}

	if err := h.userRepo.ChangePassword(r.Context(), auth.UserID, currentPassword, newPassword); err != nil {
		if errors.Is(err, repositories.ErrCurrentPasswordIncorrect) {
			utils.Error(w, http.StatusUnauthorized, "AUTH_INVALID_CREDENTIALS", "Current password is incorrect")
			return
		}
		utils.Error(w, http.StatusInternalServerError, "PASSWORD_CHANGE_FAILED", "Failed to change password")
		return
	}

	if err := h.userRepo.MarkResetTokenUsed(r.Context(), resetToken.ID); err != nil {
		slog.Error("failed to mark password change verification code used", "userId", auth.UserID, "tokenId", resetToken.ID, "error", err)
	}
	_ = h.userRepo.DeleteResetTokensByScope(r.Context(), scope)

	// Revoke every session. Logged, not fatal: the password has already changed.
	if err := h.authService.InvalidateAllUserTokens(r.Context(), auth.UserID, "password_change"); err != nil {
		slog.Error("password changed but existing sessions were not revoked", "userId", auth.UserID, "error", err)
	}

	userIP := appmw.RequestClientIP(r)
	// Audit write failure is logged loudly rather than returned (rule 6).
	if err := h.securityService.CreateAuditLog(r.Context(), services.AuditLogEntry{
		Action:     "PASSWORD_CHANGE",
		EntityType: "USER",
		EntityID:   auth.UserID,
		UserID:     auth.UserID,
		UserIP:     userIP,
		UserAgent:  r.Header.Get("User-Agent"),
		Details:    "Password changed successfully with email verification code",
	}); err != nil {
		slog.Error("failed to write PASSWORD_CHANGE audit log", "userId", auth.UserID, "error", err)
	}

	utils.Success(w, http.StatusOK, map[string]string{"message": "Password changed successfully"})
}

func (h *DashboardHandler) SupportConfig(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireAuthenticated(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		retentionDays, _ := h.userRepo.GetSupportRetentionDays(r.Context())
		utils.Success(w, http.StatusOK, map[string]interface{}{
			"retentionDays": retentionDays,
		})
		return
	case http.MethodPut:
		if auth.Role != "ADMIN" && auth.Role != "SUPER_ADMIN" {
			utils.Error(w, http.StatusForbidden, "AUTH_FORBIDDEN", "Insufficient permissions")
			return
		}
		var req struct {
			RetentionDays int `json:"retentionDays"`
		}
		if err := utils.ParseJSON(r, &req); err != nil {
			utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
			return
		}
		if req.RetentionDays < 1 {
			utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "retentionDays must be at least 1")
			return
		}
		if err := h.userRepo.SetSupportRetentionDays(r.Context(), req.RetentionDays); err != nil {
			utils.Error(w, http.StatusInternalServerError, "SUPPORT_CONFIG_UPDATE_FAILED", "Failed to update support config")
			return
		}
		utils.Success(w, http.StatusOK, map[string]interface{}{"retentionDays": req.RetentionDays})
		return
	default:
		utils.Error(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Method not allowed")
		return
	}
}

func (h *DashboardHandler) SupportThreads(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireAuthenticated(w, r)
	if !ok {
		return
	}
	_ = h.userRepo.PurgeExpiredSupportData(r.Context())

	threads, err := h.userRepo.GetSupportThreads(r.Context(), auth.UserID, auth.Role)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "SUPPORT_THREADS_FETCH_FAILED", "Failed to load support threads")
		return
	}
	utils.Success(w, http.StatusOK, threads)
}

func (h *DashboardHandler) SupportMessages(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireAuthenticated(w, r)
	if !ok {
		return
	}
	_ = h.userRepo.PurgeExpiredSupportData(r.Context())
	threadID := strings.TrimSpace(r.URL.Query().Get("threadId"))
	if threadID == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "threadId is required")
		return
	}
	messages, err := h.userRepo.GetSupportMessages(r.Context(), auth.UserID, auth.Role, threadID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "SUPPORT_MESSAGES_FETCH_FAILED", "Failed to load support messages")
		return
	}
	utils.Success(w, http.StatusOK, messages)
}

func (h *DashboardHandler) SupportSendMessage(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireAuthenticated(w, r)
	if !ok {
		return
	}
	var req struct {
		ThreadID string `json:"threadId"`
		Message  string `json:"message"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	threadID, err := h.userRepo.AddSupportMessage(
		r.Context(),
		auth.UserID,
		auth.Role,
		strings.TrimSpace(req.ThreadID),
		strings.TrimSpace(req.Message),
	)
	if err != nil {
		utils.Error(w, http.StatusBadRequest, "SUPPORT_SEND_FAILED", err.Error())
		return
	}

	utils.Success(w, http.StatusOK, map[string]string{
		"threadId": threadID,
		"message":  "Support message sent",
	})
}

func (h *DashboardHandler) SupportMarkProcessed(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireAuthenticated(w, r)
	if !ok {
		return
	}
	var req struct {
		ThreadID string `json:"threadId"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}
	if err := h.userRepo.MarkSupportThreadProcessed(r.Context(), auth.UserID, auth.Role, strings.TrimSpace(req.ThreadID)); err != nil {
		if errors.Is(err, repositories.ErrSupportForbidden) {
			utils.Error(w, http.StatusForbidden, "AUTH_FORBIDDEN", "Insufficient permissions")
			return
		}
		utils.Error(w, http.StatusInternalServerError, "SUPPORT_PROCESS_FAILED", "Failed to mark thread processed")
		return
	}
	utils.Success(w, http.StatusOK, map[string]string{"message": "Support thread marked processed"})
}

// sseTicketTTL: dead by the time a leaked ticket is found, long enough to connect.
const sseTicketTTL = 60 * time.Second

// supportStreamHeartbeat must stay under the shortest proxy idle timeout on
// the path (Render cuts at 30–120s). A comment line; no query.
const supportStreamHeartbeat = 20 * time.Second

// SupportStreamTicket issues a short-lived, single-purpose SSE credential —
// EventSource cannot send headers, and a ticket is useless elsewhere (SEC-05).
func (h *DashboardHandler) SupportStreamTicket(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireAuthenticated(w, r)
	if !ok {
		return
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		utils.Error(w, http.StatusInternalServerError, "TICKET_ISSUE_FAILED", "Failed to issue stream ticket")
		return
	}
	ticket := hex.EncodeToString(raw)
	expiresAt := time.Now().UTC().Add(sseTicketTTL)

	if err := h.userRepo.CreateSSETicket(r.Context(), hashSSETicket(ticket), auth.UserID, sseTicketPurposeSupport, expiresAt); err != nil {
		utils.Error(w, http.StatusInternalServerError, "TICKET_ISSUE_FAILED", "Failed to issue stream ticket")
		return
	}

	utils.Success(w, http.StatusOK, map[string]interface{}{
		"ticket":           ticket,
		"expiresInSeconds": int(sseTicketTTL / time.Second),
	})
}

const sseTicketPurposeSupport = "support_stream"

func hashSSETicket(ticket string) string {
	sum := sha256.Sum256([]byte(ticket))
	return hex.EncodeToString(sum[:])
}

// streamAuthFromRequest: Authorization header, else a stream ticket. Never a
// full access token in the query string.
func (h *DashboardHandler) streamAuthFromRequest(w http.ResponseWriter, r *http.Request) (*authContext, bool) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		return h.requireAuthenticated(w, r)
	}

	ticket := strings.TrimSpace(r.URL.Query().Get("ticket"))
	if ticket == "" {
		utils.Error(w, http.StatusUnauthorized, "AUTH_INVALID_TOKEN", "Invalid or missing stream ticket")
		return nil, false
	}

	userID, err := h.userRepo.ConsumeSSETicket(r.Context(), hashSSETicket(ticket), sseTicketPurposeSupport)
	if err != nil {
		utils.Error(w, http.StatusUnauthorized, "AUTH_INVALID_TOKEN", "Invalid or missing stream ticket")
		return nil, false
	}

	auth, err := h.verifyActiveRole(r.Context(), userID, "")
	if err != nil {
		utils.Error(w, http.StatusUnauthorized, "AUTH_INVALID_TOKEN", "Invalid or missing stream ticket")
		return nil, false
	}
	return auth, true
}

func (h *DashboardHandler) SupportStream(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.streamAuthFromRequest(w, r)
	if !ok {
		return
	}

	threadID := strings.TrimSpace(r.URL.Query().Get("threadId"))
	if threadID == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "threadId is required")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		utils.Error(w, http.StatusInternalServerError, "STREAM_NOT_SUPPORTED", "Streaming not supported")
		return
	}

	// Opt out of the server's WriteTimeout; failure only means periodic drops.
	if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil {
		slog.Warn("support stream could not clear its write deadline", "error", err)
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	lastCount := -1
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	// Heartbeat: the stream only writes on change, and a silent connection is
	// closed by intermediaries (`failed to pipe response`). Touches no DB (ADR-035).
	heartbeat := time.NewTicker(supportStreamHeartbeat)
	defer heartbeat.Stop()

	send := func() bool {
		messages, err := h.userRepo.GetSupportMessages(r.Context(), auth.UserID, auth.Role, threadID)
		if err != nil {
			return false
		}
		if len(messages) != lastCount {
			lastCount = len(messages)
			_, _ = w.Write([]byte("event: update\n"))
			_, _ = w.Write([]byte("data: messages\n\n"))
			flusher.Flush()
		}
		return true
	}

	if !send() {
		return
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case <-h.shutdown:
			return
		case <-heartbeat.C:
			// The only place a gone client is noticed on this stream.
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if !send() {
				return
			}
		}
	}
}

// ==================== WORKER HANDLERS ====================

func (h *DashboardHandler) WorkerRequests(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}

	data, err := h.userRepo.GetWorkerRequests(r.Context(), auth.UserID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "REQUESTS_FETCH_FAILED", "Failed to load worker requests")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) WorkerLoans(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}

	data, err := h.userRepo.GetWorkerLoans(r.Context(), auth.UserID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "LOANS_FETCH_FAILED", "Failed to load worker loans")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) WorkerTransactions(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}

	data, err := h.userRepo.GetWorkerTransactions(r.Context(), auth.UserID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "TRANSACTIONS_FETCH_FAILED", "Failed to load worker transactions")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

func (h *DashboardHandler) WorkerProfile(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}

	data, err := h.userRepo.GetWorkerProfile(r.Context(), auth.UserID)
	if err != nil {
		utils.Error(w, http.StatusInternalServerError, "PROFILE_FETCH_FAILED", "Failed to load worker profile")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

// WorkerMemberDetail returns detailed information about a specific member
func (h *DashboardHandler) WorkerMemberDetail(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN"); !ok {
		return
	}

	memberUserId := r.PathValue("memberUserId")
	if memberUserId == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Member ID is required")
		return
	}

	data, err := h.userRepo.GetMemberDetailForWorker(r.Context(), memberUserId)
	if err != nil {
		slog.Error("member detail lookup failed", "memberUserId", memberUserId, "error", err)
		if errors.Is(err, repositories.ErrMemberNotFound) {
			utils.Error(w, http.StatusNotFound, "MEMBER_NOT_FOUND", "Member not found")
			return
		}
		utils.Error(w, http.StatusInternalServerError, "MEMBER_DETAIL_FETCH_FAILED", "Failed to load member details")
		return
	}

	utils.Success(w, http.StatusOK, data)
}

// WorkerAddDeposit adds a deposit for a member
func (h *DashboardHandler) WorkerAddDeposit(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}

	memberUserId := r.PathValue("memberUserId")
	if memberUserId == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Member ID is required")
		return
	}

	var req struct {
		Amount int64  `json:"amount"`
		Notes  string `json:"notes"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	if req.Amount <= 0 {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Amount must be greater than 0")
		return
	}
	if req.Amount > utils.MaxDepositAmount {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Amount exceeds maximum allowed")
		return
	}

	receipt, err := h.userRepo.AddMemberDeposit(r.Context(), memberUserId, auth.UserID, req.Amount, req.Notes)
	if err != nil {
		if errors.Is(err, repositories.ErrMemberNotFound) {
			utils.Error(w, http.StatusNotFound, "MEMBER_NOT_FOUND", "Member not found")
			return
		}
		if errors.Is(err, repositories.ErrMemberNotActive) {
			utils.Error(w, http.StatusBadRequest, "MEMBER_NOT_ACTIVE", "Member account is not active")
			return
		}
		utils.Error(w, http.StatusInternalServerError, "DEPOSIT_FAILED", "Failed to process deposit")
		return
	}

	utils.Success(w, http.StatusOK, map[string]interface{}{
		"message":       "Deposit added successfully",
		"receiptNumber": receipt,
	})
}

// WorkerAddWithdrawal processes a withdrawal for a member
func (h *DashboardHandler) WorkerAddWithdrawal(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}

	memberUserId := r.PathValue("memberUserId")
	if memberUserId == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Member ID is required")
		return
	}

	var req struct {
		Amount int64  `json:"amount"`
		Notes  string `json:"notes"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	if req.Amount <= 0 {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Amount must be greater than 0")
		return
	}
	if req.Amount > utils.MaxWithdrawalAmount {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Amount exceeds maximum allowed")
		return
	}

	receipt, err := h.userRepo.AddMemberWithdrawal(r.Context(), memberUserId, auth.UserID, req.Amount, req.Notes)
	if err != nil {
		// Sentinels in a switch, so match order cannot pick the wrong answer.
		switch {
		case errors.Is(err, repositories.ErrMemberNotFound):
			utils.Error(w, http.StatusNotFound, "MEMBER_NOT_FOUND", "Member not found")
		case errors.Is(err, repositories.ErrMemberNotActive):
			utils.Error(w, http.StatusBadRequest, "MEMBER_NOT_ACTIVE", "Member account is not active")
		case errors.Is(err, repositories.ErrInsufficientBalance):
			utils.Error(w, http.StatusBadRequest, "INSUFFICIENT_BALANCE", err.Error())
		case errors.Is(err, repositories.ErrGuarantorBlocksWithdrawal):
			utils.Error(w, http.StatusBadRequest, "WITHDRAWAL_BLOCKED",
				"This member guarantees another member's active loan, so their savings are locked")
		case errors.Is(err, repositories.ErrActiveLoanBlocksWithdrawal):
			utils.Error(w, http.StatusBadRequest, "WITHDRAWAL_BLOCKED",
				"This member has an active loan. Enable loan.allowActiveLoanWithdrawal in settings to permit it")
		default:
			slog.Error("add member withdrawal failed", "memberUserId", memberUserId, "error", err)
			utils.Error(w, http.StatusInternalServerError, "WITHDRAWAL_FAILED", "Failed to process withdrawal")
		}
		return
	}

	utils.Success(w, http.StatusOK, map[string]interface{}{
		"message":       "Withdrawal processed successfully",
		"receiptNumber": receipt,
	})
}

// WorkerAddLoan creates a loan application for a member
func (h *DashboardHandler) WorkerAddLoan(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}

	memberUserId := r.PathValue("memberUserId")
	if memberUserId == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Member ID is required")
		return
	}

	var req struct {
		Amount       int64  `json:"amount"`
		Purpose      string `json:"purpose"`
		Installments int    `json:"installments"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	if req.Amount <= 0 {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Amount must be greater than 0")
		return
	}
	if req.Amount > utils.MaxLoanAmount {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Loan amount exceeds maximum allowed")
		return
	}

	if strings.TrimSpace(req.Purpose) == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_PURPOSE", "Purpose is required")
		return
	}
	if len(req.Purpose) > utils.MaxPurposeLength {
		utils.Error(w, http.StatusBadRequest, "INVALID_PURPOSE", "Purpose is too long")
		return
	}

	if req.Installments < 1 {
		utils.Error(w, http.StatusBadRequest, "INVALID_INSTALLMENTS", "Installments must be at least 1")
		return
	}

	loanNumber, err := h.userRepo.CreateMemberLoan(r.Context(), memberUserId, auth.UserID, req.Amount, req.Purpose, req.Installments)
	if err != nil {
		if errors.Is(err, repositories.ErrMemberNotFound) {
			utils.Error(w, http.StatusNotFound, "MEMBER_NOT_FOUND", "Member not found")
			return
		}
		if errors.Is(err, repositories.ErrMemberNotActive) {
			utils.Error(w, http.StatusBadRequest, "MEMBER_NOT_ACTIVE", "Member account is not active")
			return
		}
		if errors.Is(err, repositories.ErrInvalidInstallments) {
			utils.Error(w, http.StatusBadRequest, "INVALID_INSTALLMENTS", "Installments exceed the maximum allowed")
			return
		}
		if errors.Is(err, repositories.ErrLoanNotEligible) {
			utils.Error(w, http.StatusBadRequest, "NOT_ELIGIBLE", "Member is not eligible for a loan")
			return
		}
		if errors.Is(err, repositories.ErrLoanExceedsLimit) {
			utils.Error(w, http.StatusBadRequest, "EXCEEDS_LIMIT", "Loan amount exceeds maximum limit")
			return
		}
		if errors.Is(err, repositories.ErrActiveLoanExists) {
			utils.Error(w, http.StatusBadRequest, "ACTIVE_LOAN_EXISTS", "Member already has an active loan")
			return
		}
		utils.Error(w, http.StatusInternalServerError, "LOAN_CREATION_FAILED", "Failed to create loan")
		return
	}

	utils.Success(w, http.StatusOK, map[string]interface{}{
		"message":    "Loan created and disbursed successfully",
		"loanNumber": loanNumber,
	})
}

// WorkerAddLoanTopUp adds principal to a running loan. Staff-initiated, so no
// member confirmation; refusals are sentinels (rule 2b).
func (h *DashboardHandler) WorkerAddLoanTopUp(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}

	memberUserId := r.PathValue("memberUserId")
	if memberUserId == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Member ID is required")
		return
	}

	var req struct {
		LoanId string `json:"loanId"`
		Amount int64  `json:"amount"`
		Notes  string `json:"notes"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}
	if strings.TrimSpace(req.LoanId) == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Loan ID is required")
		return
	}
	if req.Amount <= 0 {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Amount must be greater than 0")
		return
	}
	if req.Amount > utils.MaxLoanAmount {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Amount exceeds maximum allowed")
		return
	}

	receiptNumber, err := h.userRepo.AddLoanTopUp(
		r.Context(), memberUserId, auth.UserID, strings.TrimSpace(req.LoanId), req.Amount, req.Notes)
	if err != nil {
		switch {
		case errors.Is(err, repositories.ErrMemberNotFound):
			utils.Error(w, http.StatusNotFound, "MEMBER_NOT_FOUND", "Member not found")
		case errors.Is(err, repositories.ErrMemberNotActive):
			utils.Error(w, http.StatusBadRequest, "MEMBER_NOT_ACTIVE", "Member account is not active")
		case errors.Is(err, repositories.ErrLoanNotFound):
			utils.Error(w, http.StatusNotFound, "LOAN_NOT_FOUND", "Loan not found for this member")
		case errors.Is(err, repositories.ErrLoanNotActive):
			utils.Error(w, http.StatusConflict, "LOAN_NOT_ACTIVE",
				"Only an active loan can be increased. A completed or defaulted loan needs a new application")
		case errors.Is(err, repositories.ErrTopUpExceedsLimit):
			// The message carries the ceiling figures staff need.
			utils.Error(w, http.StatusConflict, "TOPUP_EXCEEDS_LIMIT", err.Error())
		default:
			slog.Error("loan top-up failed", "memberUserId", memberUserId, "loanId", req.LoanId, "error", err)
			utils.Error(w, http.StatusInternalServerError, "TOPUP_FAILED", "Failed to increase the loan")
		}
		return
	}

	utils.Success(w, http.StatusOK, map[string]interface{}{
		"message":       "Loan increased successfully",
		"receiptNumber": receiptNumber,
	})
}

// WorkerAddLoanPayment records a loan payment for a member
func (h *DashboardHandler) WorkerAddLoanPayment(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "WORKER", "ADMIN", "SUPER_ADMIN")
	if !ok {
		return
	}

	memberUserId := r.PathValue("memberUserId")
	if memberUserId == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Member ID is required")
		return
	}

	var req struct {
		LoanId string `json:"loanId"`
		Amount int64  `json:"amount"`
		Notes  string `json:"notes"`
	}
	if err := utils.ParseJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	if req.LoanId == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "Loan ID is required")
		return
	}

	if req.Amount <= 0 {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Amount must be greater than 0")
		return
	}
	if req.Amount > utils.MaxLoanPaymentAmount {
		utils.Error(w, http.StatusBadRequest, "INVALID_AMOUNT", "Payment amount exceeds maximum allowed")
		return
	}

	receiptNumber, err := h.userRepo.AddMemberLoanPayment(r.Context(), memberUserId, auth.UserID, req.LoanId, req.Amount, req.Notes)
	if err != nil {
		slog.Error("add member loan payment failed", "memberUserId", memberUserId, "error", err)
		if errors.Is(err, repositories.ErrMemberNotFound) || errors.Is(err, repositories.ErrLoanNotFound) {
			utils.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		if errors.Is(err, repositories.ErrMemberNotActive) {
			utils.Error(w, http.StatusBadRequest, "MEMBER_NOT_ACTIVE", "Member account is not active")
			return
		}
		if errors.Is(err, repositories.ErrLoanNotActive) {
			utils.Error(w, http.StatusBadRequest, "LOAN_NOT_ACTIVE", "This loan is not active")
			return
		}
		// Also fires when two payments race and the second loses.
		if errors.Is(err, repositories.ErrRepaymentExceedsBalance) {
			utils.Error(w, http.StatusConflict, "EXCEEDS_REMAINING", "Payment amount exceeds the remaining loan balance")
			return
		}
		utils.Error(w, http.StatusInternalServerError, "PAYMENT_FAILED", "Failed to process loan payment")
		return
	}

	utils.Success(w, http.StatusOK, map[string]interface{}{
		"message":       "Loan payment processed successfully",
		"receiptNumber": receiptNumber,
	})
}
