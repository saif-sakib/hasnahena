package repositories

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"

	"hasnahena/apps/api/internal/utils"
)

var (
	ErrMemberProfileUnavailable = errors.New("active member account required")
	ErrTemporaryPassword        = errors.New("choose a new password before editing your profile")
	ErrEmailUnchanged           = errors.New("new email is the current email")
	ErrInvalidEmailChangeCode   = errors.New("invalid or expired email change code")
)

type MemberProfileAddress struct {
	HouseNo       string `json:"houseNo"`
	RoadNo        string `json:"roadNo"`
	Village       string `json:"village"`
	Union         string `json:"union"`
	PoliceStation string `json:"policeStation"`
	District      string `json:"district"`
}

type MemberProfileUpdate struct {
	NameEn           *string               `json:"nameEn"`
	NameBn           *string               `json:"nameBn"`
	MaritalStatus    *string               `json:"maritalStatus"`
	PermanentAddress *MemberProfileAddress `json:"permanentAddress"`
	PresentAddress   *MemberProfileAddress `json:"presentAddress"`
}

type memberProfileCredentials struct {
	email        string
	phone        string
	passwordHash string
}

func lockMemberProfile(ctx context.Context, tx pgx.Tx, userID string) (memberProfileCredentials, error) {
	var member memberProfileCredentials
	var temporaryPassword bool
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(email, ''), phone, "passwordHash", `+mustChangePasswordSQL+`
		FROM users WHERE id = $1 AND role = 'MEMBER' AND status = 'ACTIVE'
		FOR UPDATE
	`, userID).Scan(&member.email, &member.phone, &member.passwordHash, &temporaryPassword)
	if errors.Is(err, pgx.ErrNoRows) {
		return member, ErrMemberProfileUnavailable
	}
	if err != nil {
		return member, err
	}
	if temporaryPassword {
		return member, ErrTemporaryPassword
	}
	return member, nil
}

func (r *UserRepository) UpdateMemberProfile(ctx context.Context, userID, password string, update MemberProfileUpdate) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // rollback after a successful commit is a no-op

	member, err := lockMemberProfile(ctx, tx, userID)
	if err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(member.passwordHash), []byte(password)) != nil {
		return ErrCurrentPasswordIncorrect
	}

	changed := make([]string, 0, 4)
	if update.NameEn != nil || update.NameBn != nil {
		tag, err := tx.Exec(ctx, `
			UPDATE users
			SET "nameEn" = COALESCE($2, "nameEn"),
			    "nameBn" = NULLIF(COALESCE($3, "nameBn"), '')
			WHERE id = $1
			  AND (($2 IS NOT NULL AND "nameEn" IS DISTINCT FROM $2)
				OR ($3 IS NOT NULL AND COALESCE("nameBn", '') IS DISTINCT FROM $3))
		`, userID, update.NameEn, update.NameBn)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			changed = append(changed, "name")
		}
	}

	if update.MaritalStatus != nil {
		tag, err := tx.Exec(ctx, `
			UPDATE users SET "maritalStatus" = $2
			WHERE id = $1 AND "maritalStatus" IS DISTINCT FROM $2
		`, userID, *update.MaritalStatus)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			changed = append(changed, "marital status")
		}
	}

	for _, address := range []struct {
		field string
		kind  string
		value *MemberProfileAddress
	}{
		{"permanentAddress", "PERMANENT", update.PermanentAddress},
		{"presentAddress", "PRESENT", update.PresentAddress},
	} {
		if address.value == nil {
			continue
		}
		a := address.value
		tag, err := tx.Exec(ctx, `
			INSERT INTO addresses ("userId", type, "houseNo", "roadNo", village, "union", "policeStation", district)
			VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6, $7, $8)
			ON CONFLICT ("userId", type) DO UPDATE SET
				"houseNo" = EXCLUDED."houseNo", "roadNo" = EXCLUDED."roadNo", village = EXCLUDED.village,
				"union" = EXCLUDED."union", "policeStation" = EXCLUDED."policeStation", district = EXCLUDED.district
			WHERE (addresses."houseNo", addresses."roadNo", addresses.village, addresses."union",
			       addresses."policeStation", addresses.district) IS DISTINCT FROM
			      (EXCLUDED."houseNo", EXCLUDED."roadNo", EXCLUDED.village, EXCLUDED."union",
			       EXCLUDED."policeStation", EXCLUDED.district)
		`, userID, address.kind, a.HouseNo, a.RoadNo, a.Village, a.Union, a.PoliceStation, a.District)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			changed = append(changed, address.field)
		}
	}

	if len(changed) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE users SET "updatedAt" = NOW() WHERE id = $1`, userID); err != nil {
			return err
		}
		if err := r.insertAuditLogTx(ctx, tx, "PROFILE_UPDATED", "USER", userID, userID,
			"Updated "+strings.Join(changed, ", ")); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

const (
	MemberEmailChangeScopePrefix = "email-change:"
	MemberEmailChangeLifetime    = 10 * time.Minute
)

type MemberEmailChangeChallenge struct {
	ID           string
	CurrentEmail string
	CurrentCode  string
	NewCode      string
}

// The session key is derived from the signed-in session with a server secret.
// Bind the challenge to that session, the precise address, and the account's
// current credentials so a password reset or contact change invalidates it.
func (m memberProfileCredentials) emailChangeSecret(sessionKey, newEmail, currentCode, newCode string) string {
	return strings.Join([]string{sessionKey, m.passwordHash, m.email, m.phone, newEmail, currentCode, newCode}, "\x00")
}

func (r *UserRepository) StartMemberEmailChange(ctx context.Context, userID, password, newEmail, sessionKey string) (MemberEmailChangeChallenge, error) {
	var challenge MemberEmailChangeChallenge
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return challenge, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // rollback after a successful commit is a no-op

	member, err := lockMemberProfile(ctx, tx, userID)
	if err != nil {
		return challenge, err
	}
	if bcrypt.CompareHashAndPassword([]byte(member.passwordHash), []byte(password)) != nil {
		return challenge, ErrCurrentPasswordIncorrect
	}
	if strings.EqualFold(strings.TrimSpace(member.email), newEmail) {
		return challenge, ErrEmailUnchanged
	}
	// Legacy records can have a phone number in the email column (ADR-036).
	if strings.Contains(member.email, "@") {
		challenge.CurrentEmail = strings.TrimSpace(member.email)
		challenge.CurrentCode, err = utils.RandomString(6, "0123456789")
		if err != nil {
			return challenge, err
		}
	}
	for challenge.NewCode == challenge.CurrentCode || challenge.NewCode == "" {
		challenge.NewCode, err = utils.RandomString(6, "0123456789")
		if err != nil {
			return challenge, err
		}
	}

	scope := MemberEmailChangeScopePrefix + userID
	if _, err := tx.Exec(ctx, `DELETE FROM password_reset_tokens WHERE scope = $1`, scope); err != nil {
		return challenge, err
	}
	// Keep the pending address out of storage. The hash binds it to the codes,
	// and the phone lets the existing erasure path remove an abandoned request.
	secret := member.emailChangeSecret(sessionKey, newEmail, challenge.CurrentCode, challenge.NewCode)
	challenge.ID, err = createResetToken(ctx, tx, scope, secret, "", member.phone, time.Now().UTC().Add(MemberEmailChangeLifetime))
	if err != nil {
		return challenge, err
	}
	return challenge, tx.Commit(ctx)
}

func (r *UserRepository) DiscardMemberEmailChange(ctx context.Context, userID, challengeID string) error {
	_, err := r.db.Exec(ctx, `DELETE FROM password_reset_tokens WHERE id = $1 AND scope = $2`,
		challengeID, MemberEmailChangeScopePrefix+userID)
	return err
}

func (r *UserRepository) ConfirmMemberEmailChange(
	ctx context.Context, userID, newEmail, currentCode, newCode, sessionKey string, revocationTTL time.Duration,
) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // rollback after a successful commit is a no-op

	member, err := lockMemberProfile(ctx, tx, userID)
	if err != nil {
		return err
	}
	secret := member.emailChangeSecret(sessionKey, newEmail, currentCode, newCode)
	spent, err := tx.Exec(ctx, `
		DELETE FROM password_reset_tokens
		WHERE scope = $1 AND "tokenHash" = $2 AND "usedAt" IS NULL AND "expiresAt" > clock_timestamp()
	`, MemberEmailChangeScopePrefix+userID, hashResetSecret(secret))
	if err != nil {
		return err
	}
	if spent.RowsAffected() != 1 {
		return ErrInvalidEmailChangeCode
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET email = $2, "updatedAt" = NOW() WHERE id = $1`, userID, newEmail); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_email_live_key" {
			return ErrDuplicateContact
		}
		return err
	}
	if err := deleteForgotPasswordTokens(ctx, tx, member.email, member.phone); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM password_reset_tokens WHERE scope = $1`, PasswordChangeScope(userID)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sse_tickets WHERE "userId" = $1`, userID); err != nil {
		return err
	}
	if err := r.insertAuditLogTx(ctx, tx, "PROFILE_UPDATED", "USER", userID, userID,
		"Verified and updated email"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, revokeAllUserTokensSQL,
		TokenRevocationMarker(userID), userID, EmailChangeRevocationReason, revocationTTL.Seconds()); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
