package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"hasnahena/apps/api/internal/repositories"
	"hasnahena/apps/api/internal/services"
	"hasnahena/apps/api/internal/utils"
)

func (h *DashboardHandler) UpdateMemberProfile(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "MEMBER")
	if !ok {
		return
	}

	var req struct {
		CurrentPassword string `json:"currentPassword"`
		repositories.MemberProfileUpdate
	}
	if err := utils.ParseStrictJSON(r, &req); err != nil || !validProfilePassword(req.CurrentPassword) ||
		!validMemberProfileUpdate(req.MemberProfileUpdate) {
		utils.Error(w, http.StatusBadRequest, "INVALID_PROFILE_UPDATE", "Enter your current password and valid profile details")
		return
	}
	ctx := r.Context()
	err := h.securityService.TakeRateLimit(ctx, services.RateLimitActionMemberProfile, auth.UserID)
	if err == nil {
		err = h.userRepo.UpdateMemberProfile(ctx, auth.UserID, strings.TrimSpace(req.CurrentPassword), req.MemberProfileUpdate)
	}
	if err != nil {
		writeMemberProfileError(w, err)
		return
	}
	utils.Success(w, http.StatusOK, nil)
}

func validProfilePassword(password string) bool {
	password = strings.TrimSpace(password)
	return len(password) > 0 && len(password) <= 72 // bcrypt password length is in bytes.
}

// Match registration's address structure and limits, including an optional road.
func validMemberProfileUpdate(update repositories.MemberProfileUpdate) bool {
	if update.NameEn == nil && update.NameBn == nil && update.MaritalStatus == nil &&
		update.PermanentAddress == nil && update.PresentAddress == nil {
		return false
	}
	if update.NameEn != nil && !trimProfileText(update.NameEn, 80, true) {
		return false
	}
	if update.NameBn != nil && !trimProfileText(update.NameBn, 80, false) {
		return false
	}
	if update.MaritalStatus != nil && *update.MaritalStatus != "UNMARRIED" && *update.MaritalStatus != "MARRIED" {
		return false
	}
	for _, a := range []*repositories.MemberProfileAddress{update.PermanentAddress, update.PresentAddress} {
		if a == nil {
			continue
		}
		if !trimProfileText(&a.HouseNo, 50, true) || !trimProfileText(&a.RoadNo, 50, false) ||
			!trimProfileText(&a.Village, 80, true) || !trimProfileText(&a.Union, 80, true) ||
			!trimProfileText(&a.PoliceStation, 80, true) || !trimProfileText(&a.District, 80, true) {
			return false
		}
	}
	return true
}

func trimProfileText(value *string, limit int, required bool) bool {
	*value = strings.TrimSpace(*value)
	if (required && *value == "") || utf8.RuneCountInString(*value) > limit {
		return false
	}
	return !strings.ContainsFunc(*value, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	})
}

func emailForProfileChange(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	addr, err := mail.ParseAddress(value)
	if len(value) > 254 || err != nil || addr.Address != value || addr.Name != "" {
		return ""
	}
	return value
}

func (h *DashboardHandler) RequestMemberEmailChange(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "MEMBER")
	if !ok {
		return
	}

	var req struct {
		Email           string `json:"email"`
		CurrentPassword string `json:"currentPassword"`
		Locale          string `json:"locale"`
	}
	if err := utils.ParseStrictJSON(r, &req); err != nil || !validProfilePassword(req.CurrentPassword) {
		utils.Error(w, http.StatusBadRequest, "INVALID_PROFILE_UPDATE", "Enter a current password and new email address")
		return
	}
	email := emailForProfileChange(req.Email)
	if email == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_EMAIL", "Enter a valid email address")
		return
	}

	ctx := r.Context()
	if err := h.securityService.TakeRateLimit(ctx, services.RateLimitActionMemberEmailRequest, auth.UserID); err != nil {
		writeMemberProfileError(w, err)
		return
	}
	requiresCurrentCode, err := h.authService.RequestMemberEmailChange(ctx, auth.UserID, auth.token, strings.TrimSpace(req.CurrentPassword), email, req.Locale)
	if err != nil {
		writeMemberProfileError(w, err)
		return
	}
	utils.Success(w, http.StatusOK, map[string]interface{}{
		"requiresCurrentCode": requiresCurrentCode,
		"expiresInMinutes":    int(repositories.MemberEmailChangeLifetime / time.Minute),
	})
}

func (h *DashboardHandler) ConfirmMemberEmailChange(w http.ResponseWriter, r *http.Request) {
	auth, ok := h.requireRoles(w, r, "MEMBER")
	if !ok {
		return
	}

	var req struct {
		Email       string `json:"email"`
		CurrentCode string `json:"currentCode"`
		NewCode     string `json:"newCode"`
	}
	if err := utils.ParseStrictJSON(r, &req); err != nil {
		utils.Error(w, http.StatusBadRequest, "INVALID_PROFILE_UPDATE", "Invalid request body")
		return
	}
	email := emailForProfileChange(req.Email)
	if email == "" {
		utils.Error(w, http.StatusBadRequest, "INVALID_EMAIL", "Enter a valid email address")
		return
	}
	currentCode, newCode := strings.TrimSpace(req.CurrentCode), strings.TrimSpace(req.NewCode)
	if !isMemberEmailCode(newCode) || (currentCode != "" && !isMemberEmailCode(currentCode)) {
		writeMemberProfileError(w, repositories.ErrInvalidEmailChangeCode)
		return
	}

	ctx := r.Context()
	err := h.securityService.TakeRateLimit(ctx, services.RateLimitActionMemberEmailConfirm, auth.UserID)
	if err == nil {
		err = h.authService.ConfirmMemberEmailChange(ctx, auth.UserID, auth.token, email, currentCode, newCode)
	}
	if err != nil {
		writeMemberProfileError(w, err)
		return
	}
	utils.Success(w, http.StatusOK, nil)
}

func isMemberEmailCode(code string) bool {
	return len(code) == 6 && !strings.ContainsFunc(code, func(r rune) bool {
		return r < '0' || r > '9'
	})
}

func writeMemberProfileError(w http.ResponseWriter, err error) {
	var limited *services.ErrRateLimited
	switch {
	case errors.As(err, &limited):
		w.Header().Set("Retry-After", strconv.Itoa(limited.RetryAfterSeconds))
		utils.Error(w, http.StatusTooManyRequests, "PROFILE_RATE_LIMITED", "Too many attempts. Try again later")
	case errors.Is(err, repositories.ErrCurrentPasswordIncorrect):
		utils.Error(w, http.StatusUnprocessableEntity, "CURRENT_PASSWORD_INCORRECT", "Current password is incorrect")
	case errors.Is(err, repositories.ErrMemberProfileUnavailable):
		utils.Error(w, http.StatusForbidden, "AUTH_FORBIDDEN", "An active member account is required")
	case errors.Is(err, repositories.ErrTemporaryPassword):
		utils.Error(w, http.StatusConflict, "TEMPORARY_PASSWORD", "Change your temporary password before editing your profile")
	case errors.Is(err, repositories.ErrEmailUnchanged):
		utils.Error(w, http.StatusBadRequest, "EMAIL_UNCHANGED", "Enter a different email address")
	case errors.Is(err, repositories.ErrInvalidEmailChangeCode):
		utils.Error(w, http.StatusBadRequest, "INVALID_EMAIL_CODE", "The verification code is incorrect or has expired")
	case errors.Is(err, repositories.ErrDuplicateContact):
		utils.Error(w, http.StatusConflict, "EMAIL_UNAVAILABLE", "This email cannot be used. Enter a different address")
	case errors.Is(err, services.ErrEmailNotConfigured), errors.Is(err, services.ErrEmailChangeDelivery):
		utils.Error(w, http.StatusServiceUnavailable, "EMAIL_CHANGE_DELIVERY_FAILED", "Could not send the verification code. Try again later")
	default:
		slog.Error("member profile update failed", "error", err)
		utils.Error(w, http.StatusInternalServerError, "UPDATE_PROFILE_FAILED", "Could not update your profile")
	}
}
