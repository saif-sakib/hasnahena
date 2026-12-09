//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"hasnahena/apps/api/internal/repositories"
)

const (
	memberProfilePath   = "/v1/dashboard/member/profile"
	emailRequestPath    = memberProfilePath + "/email/request-code"
	emailConfirmPath    = memberProfilePath + "/email/confirm"
	profileTestPassword = "Fixture-Pass-6"
)

func profileFixture(t *testing.T, id, email, phone string) string {
	t.Helper()
	user := seedAuthUser(t, id, email, phone, profileTestPassword, "ACTIVE")
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM password_reset_tokens WHERE phone = $1`, phone)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM rate_limits WHERE id LIKE $1`, "%:"+id)
	})
	return user
}

func requireProfileStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d: %s", rec.Code, want, rec.Body.String())
	}
}

func TestMemberProfileEditsOnlyOwnedNamesAndAddresses(t *testing.T) {
	r := testRouter(t)
	user := profileFixture(t, "profile-details", "profile-details@example.test", "01977600001")
	token := mintTokenIssuedAt(t, user, "MEMBER", time.Now().Add(-time.Minute))
	ctx := context.Background()
	_, err := testPool.Exec(ctx, `UPDATE users SET "nidNumber" = '2199991213', "dateOfBirth" = '1984-02-09' WHERE id = $1`, user)
	if err != nil {
		t.Fatal(err)
	}
	patch := func(body any) *httptest.ResponseRecorder {
		return call(t, r, http.MethodPatch, memberProfilePath, "", token, body)
	}
	before := auditCount(t, "PROFILE_UPDATED", user)
	for _, field := range []string{"nidNumber", "dateOfBirth", "email", "phone", "role", "userId"} {
		t.Run(field, func(t *testing.T) {
			requireProfileStatus(t, patch(map[string]string{
				"currentPassword": profileTestPassword, "nameEn": "Unauthorised edit", field: "tampered",
			}), http.StatusBadRequest)
		})
	}
	requireProfileStatus(t, patch(map[string]string{
		"currentPassword": "wrong-password", "nameEn": "Unauthorised edit",
	}), http.StatusUnprocessableEntity)
	if auditCount(t, "PROFILE_UPDATED", user) != before {
		t.Fatal("a refused write created an audit entry")
	}

	validUpdate := map[string]any{
		"currentPassword": profileTestPassword, "nameEn": "  Karim Ahmed  ", "nameBn": "করিম আহমেদ",
		"presentAddress": map[string]string{
			"houseNo": "12", "roadNo": "7", "village": "Bhekutia",
			"union": "Chanchra", "policeStation": "Kotwali", "district": "Jashore",
		},
		"permanentAddress": map[string]string{
			"houseNo": "4", "village": "Ramnagar", "union": "Ramnagar", "policeStation": "Kotwali", "district": "Jashore",
		},
	}
	requireProfileStatus(t, patch(validUpdate), http.StatusOK)
	requireProfileStatus(t, patch(validUpdate), http.StatusOK)
	rec := call(t, r, http.MethodGet, memberProfilePath, "", token, nil)
	requireProfileStatus(t, rec, http.StatusOK)
	var response struct {
		Data struct {
			Profile struct {
				NameEn, NameBn, NIDNumber, DateOfBirth, Email string
				PresentAddress, PermanentAddress              repositories.MemberProfileAddress
			}
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	p := response.Data.Profile
	if p.NameEn != "Karim Ahmed" || p.NameBn != "করিম আহমেদ" || p.NIDNumber != "2199991213" ||
		!strings.HasPrefix(p.DateOfBirth, "1984-02-09") || p.Email != "profile-details@example.test" ||
		p.PresentAddress.RoadNo != "7" || p.PermanentAddress.Village != "Ramnagar" {
		t.Fatalf("unexpected saved profile: %+v", p)
	}
	if got := auditCount(t, "PROFILE_UPDATED", user) - before; got != 1 {
		t.Errorf("profile audit entries = %d, want one real change", got)
	}
}

func TestMemberCanUpdateMaritalStatus(t *testing.T) {
	r := testRouter(t)
	user := profileFixture(t, "profile-marital-status", "profile-marital-status@example.test", "01977600006")
	token := mintTokenIssuedAt(t, user, "MEMBER", time.Now().Add(-time.Minute))
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `
		UPDATE users SET "maritalStatus" = 'MARRIED', "childrenCount" = 2 WHERE id = $1
	`, user); err != nil {
		t.Fatal(err)
	}
	patch := func(body any) *httptest.ResponseRecorder {
		return call(t, r, http.MethodPatch, memberProfilePath, "", token, body)
	}
	before := auditCount(t, "PROFILE_UPDATED", user)

	valid := map[string]string{"currentPassword": profileTestPassword, "maritalStatus": "UNMARRIED"}
	requireProfileStatus(t, patch(valid), http.StatusOK)
	requireProfileStatus(t, patch(valid), http.StatusOK)
	profile := call(t, r, http.MethodGet, memberProfilePath, "", token, nil)
	requireProfileStatus(t, profile, http.StatusOK)
	if !strings.Contains(profile.Body.String(), `"maritalStatus":"UNMARRIED"`) {
		t.Fatal("profile did not return the updated marital status")
	}

	requireProfileStatus(t, patch(map[string]string{
		"currentPassword": "wrong-password", "maritalStatus": "MARRIED",
	}), http.StatusUnprocessableEntity)
	requireProfileStatus(t, patch(map[string]string{
		"currentPassword": profileTestPassword, "maritalStatus": "OTHER",
	}), http.StatusBadRequest)
	requireProfileStatus(t, patch(map[string]any{
		"currentPassword": profileTestPassword, "maritalStatus": "MARRIED", "childrenCount": 0,
	}), http.StatusBadRequest)

	var status string
	var children int
	err := testPool.QueryRow(ctx, `
		SELECT "maritalStatus"::text, "childrenCount" FROM users WHERE id = $1
	`, user).Scan(&status, &children)
	if err != nil {
		t.Fatal(err)
	}
	if status != "UNMARRIED" || children != 2 {
		t.Fatalf("saved marital status = %q and children count = %d", status, children)
	}
	if got := auditCount(t, "PROFILE_UPDATED", user) - before; got != 1 {
		t.Errorf("profile audit entries = %d, want one real change", got)
	}
}

type profileMail struct{ to, code string }

var profileCodeLine = regexp.MustCompile(`(?:Code|কোড): ([0-9]{6})`)

func profileMailStub(t *testing.T) (chi.Router, <-chan profileMail) {
	t.Helper()
	inbox := make(chan profileMail, 10)
	r := routerWithEmailStub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var mail struct {
			To          []struct{ Email string }
			TextContent string
		}
		if err := json.NewDecoder(r.Body).Decode(&mail); err != nil || len(mail.To) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		code := profileCodeLine.FindStringSubmatch(mail.TextContent)
		if len(code) != 2 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		inbox <- profileMail{mail.To[0].Email, code[1]}
		w.WriteHeader(http.StatusCreated)
	}))
	return r, inbox
}

func readProfileMail(t *testing.T, inbox <-chan profileMail, to string) string {
	t.Helper()
	select {
	case mail := <-inbox:
		if mail.to != to {
			t.Fatalf("code sent to %q, want %q", mail.to, to)
		}
		return mail.code
	default:
		t.Fatalf("no code sent to %s", to)
		return ""
	}
}

func requestProfileEmail(t *testing.T, r chi.Router, token, email, locale string) *httptest.ResponseRecorder {
	t.Helper()
	return call(t, r, http.MethodPost, emailRequestPath, "", token, map[string]string{
		"email": email, "currentPassword": profileTestPassword, "locale": locale,
	})
}

func confirmProfileEmail(t *testing.T, r chi.Router, token, email, currentCode, newCode string) *httptest.ResponseRecorder {
	t.Helper()
	return call(t, r, http.MethodPost, emailConfirmPath, "", token, map[string]string{
		"email": email, "currentCode": currentCode, "newCode": newCode,
	})
}

func TestMemberEmailChangeRequiresBothInboxesAndRevokesSessions(t *testing.T) {
	r, inbox := profileMailStub(t)
	const (
		oldEmail = "profile-old@example.test"
		newEmail = "profile-new@example.test"
		phone    = "01977600002"
	)
	user := profileFixture(t, "profile-email", oldEmail, phone)
	token := mintTokenIssuedAt(t, user, "MEMBER", time.Now().Add(-time.Minute))
	otherSession := mintTokenIssuedAt(t, user, "MEMBER", time.Now().Add(-2*time.Minute))
	issueResetLink(t, "profile-old-mail-reset", oldEmail, phone)
	auditBefore := auditCount(t, "PROFILE_UPDATED", user)

	requireProfileStatus(t, call(t, r, http.MethodPost, emailRequestPath, "", token,
		map[string]string{"email": newEmail, "currentPassword": "wrong-password"}), http.StatusUnprocessableEntity)
	if len(inbox) != 0 {
		t.Fatal("a wrong password triggered email delivery")
	}
	rec := requestProfileEmail(t, r, token, "  PROFILE-NEW@example.test ", "bn")
	requireProfileStatus(t, rec, http.StatusOK)
	oldCode := readProfileMail(t, inbox, oldEmail)
	newCode := readProfileMail(t, inbox, newEmail)
	if oldCode == newCode {
		t.Fatal("both mailboxes received the same code")
	}
	if strings.Contains(rec.Body.String(), oldCode) || strings.Contains(rec.Body.String(), newCode) {
		t.Fatal("issuance exposed a verification code")
	}
	requireProfileStatus(t, confirmProfileEmail(t, r, token, newEmail, "", newCode), http.StatusBadRequest)
	requireProfileStatus(t, confirmProfileEmail(t, r, token, "different@example.test", oldCode, newCode), http.StatusBadRequest)
	requireProfileStatus(t, confirmProfileEmail(t, r, otherSession, newEmail, oldCode, newCode), http.StatusBadRequest)
	if got := auditCount(t, "PROFILE_UPDATED", user) - auditBefore; got != 0 {
		t.Fatalf("unverified email change wrote %d audit entries", got)
	}

	status := make(chan int, 2)
	for i := 0; i < cap(status); i++ {
		go func() {
			status <- confirmProfileEmail(t, r, token, newEmail, oldCode, newCode).Code
		}()
	}
	first, second := <-status, <-status
	if first != http.StatusOK {
		first, second = second, first
	}
	if first != http.StatusOK || (second != http.StatusBadRequest && second != http.StatusUnauthorized) {
		t.Fatalf("concurrent confirmation statuses = %d, %d", first, second)
	}
	if got := auditCount(t, "PROFILE_UPDATED", user) - auditBefore; got != 1 {
		t.Fatalf("email change wrote %d audit entries", got)
	}

	var revokedAt time.Time
	err := testPool.QueryRow(context.Background(), `SELECT "createdAt" FROM token_blacklist WHERE "tokenHash" = $1`,
		repositories.TokenRevocationMarker(user)).Scan(&revokedAt)
	if err != nil {
		t.Fatal(err)
	}
	sameSecond := mintTokenIssuedAt(t, user, "MEMBER", revokedAt)
	for _, revoked := range []string{token, otherSession, sameSecond} {
		requireProfileStatus(t, call(t, r, http.MethodGet, memberProfilePath, "", revoked, nil), http.StatusUnauthorized)
	}
	requireProfileStatus(t, call(t, r, http.MethodPost, "/v1/auth/reset-password", "", "",
		map[string]string{"token": "profile-old-mail-reset", "password": "Brand-New-Pass-9"}), http.StatusBadRequest)

	requireProfileStatus(t, call(t, r, http.MethodPost, "/v1/auth/login", "", "",
		map[string]string{"identifier": oldEmail, "password": profileTestPassword}), http.StatusUnauthorized)
	for _, identifier := range []string{newEmail, phone} {
		login := call(t, r, http.MethodPost, "/v1/auth/login", "", "",
			map[string]string{"identifier": identifier, "password": profileTestPassword})
		requireProfileStatus(t, login, http.StatusOK)
		var result struct{ Data struct{ AccessToken string } }
		if err := json.Unmarshal(login.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		requireProfileStatus(t, call(t, r, http.MethodGet, memberProfilePath, "", result.Data.AccessToken, nil), http.StatusOK)
	}
}

func TestMemberWithoutEmailCanAddOneAfterVerification(t *testing.T) {
	r, inbox := profileMailStub(t)
	const (
		phone      = "01977600003"
		newEmail   = "profile-first-email@example.test"
		takenEmail = "profile-taken@example.test"
	)
	// Some legacy rows have the phone copied into the email column (ADR-036).
	user := profileFixture(t, "profile-no-email", phone, phone)
	profileFixture(t, "profile-other-email", takenEmail, "01977600004")
	token := mintTokenIssuedAt(t, user, "MEMBER", time.Now().Add(-time.Minute))

	requireProfileStatus(t, requestProfileEmail(t, r, token, takenEmail, "en"), http.StatusOK)
	takenCode := readProfileMail(t, inbox, takenEmail)
	requireProfileStatus(t, confirmProfileEmail(t, r, token, takenEmail, "", takenCode), http.StatusConflict)

	rec := requestProfileEmail(t, r, token, newEmail, "en")
	requireProfileStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"requiresCurrentCode":false`) {
		t.Fatal("first-time email setup asked for a current email code")
	}
	expiredCode := readProfileMail(t, inbox, newEmail)
	var secondsLeft float64
	err := testPool.QueryRow(context.Background(),
		`SELECT EXTRACT(EPOCH FROM ("expiresAt" - NOW())) FROM password_reset_tokens WHERE scope = $1`,
		repositories.MemberEmailChangeScopePrefix+user).Scan(&secondsLeft)
	if err != nil || secondsLeft < 540 || secondsLeft > 600 {
		t.Fatalf("challenge lifetime had %.1f seconds left: %v", secondsLeft, err)
	}
	_, err = testPool.Exec(context.Background(), `UPDATE password_reset_tokens SET "expiresAt" = NOW() WHERE scope = $1`,
		repositories.MemberEmailChangeScopePrefix+user)
	if err != nil {
		t.Fatal(err)
	}
	requireProfileStatus(t, confirmProfileEmail(t, r, token, newEmail, "", expiredCode), http.StatusBadRequest)
	requireProfileStatus(t, requestProfileEmail(t, r, token, newEmail, "en"), http.StatusOK)
	newCode := readProfileMail(t, inbox, newEmail)
	requireProfileStatus(t, requestProfileEmail(t, r, token, newEmail, "en"), http.StatusTooManyRequests)
	requireProfileStatus(t, confirmProfileEmail(t, r, token, newEmail, "", newCode), http.StatusOK)
}

func TestMemberEmailChangeFailsClosedWithTemporaryPasswordOrDeliveryFailure(t *testing.T) {
	r := routerWithEmailStub(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	const phone = "01977600005"
	user := profileFixture(t, "profile-email-delivery", "", phone)
	token := mintTokenIssuedAt(t, user, "MEMBER", time.Now().Add(-time.Minute))
	ctx := context.Background()
	repo := repositories.NewUserRepository(testPool)
	err := repo.CreateResetToken(ctx, repositories.ResetScopeFirstLogin, "temp-marker", "", phone, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	const target = "profile-undeliverable@example.test"
	requireProfileStatus(t, requestProfileEmail(t, r, token, target, "en"), http.StatusConflict)
	if _, err := testPool.Exec(ctx, `DELETE FROM password_reset_tokens WHERE phone = $1`, phone); err != nil {
		t.Fatal(err)
	}
	requireProfileStatus(t, requestProfileEmail(t, r, token, target, "en"), http.StatusServiceUnavailable)
	var email *string
	var hasChallenge bool
	err = testPool.QueryRow(ctx, `
		SELECT email, EXISTS (SELECT 1 FROM password_reset_tokens WHERE scope = $2)
		FROM users WHERE id = $1
	`, user, repositories.MemberEmailChangeScopePrefix+user).Scan(&email, &hasChallenge)
	if err != nil {
		t.Fatal(err)
	}
	if email != nil || hasChallenge {
		t.Fatal("failed delivery left an email address or a usable challenge")
	}
}
