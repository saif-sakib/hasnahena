package repositories

// What a member sees about their own money. Read-only — a member requests and
// confirms, never moves money (rule 4).

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"hasnahena/apps/api/internal/money"
)

type DashboardStats struct {
	CurrentBalance  int64 `json:"currentBalance"`
	TotalDeposited  int64 `json:"totalDeposited"`
	LoanBalance     int64 `json:"loanBalance"`
	LoanEligibility int64 `json:"loanEligibility"`
}

// PendingConfirmation is a staff posting awaiting the member's agreement.
// ID is the receipt number (ADR-044).
type PendingConfirmation struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Amount int64  `json:"amount"`
	Date   string `json:"date"`
}

type GuarantorRequest struct {
	ID           string `json:"id"`
	BorrowerName string `json:"borrowerName"`
	LoanAmount   int64  `json:"loanAmount"`
	RequestDate  string `json:"requestDate"`
}

type ActiveLoan struct {
	// The loan number, which is the loan's id.
	ID                string `json:"id"`
	RemainingAmount   int64  `json:"remainingAmount"`
	NextInstallment   int64  `json:"nextInstallment"`
	NextDueDate       string `json:"nextDueDate"`
	PaidInstallments  int    `json:"paidInstallments"`
	TotalInstallments int    `json:"totalInstallments"`
	// Due instalments unpaid, from money.MissedInstallments.
	MissedInstallments int  `json:"missedInstallments"`
	IsOverdue          bool `json:"isOverdue"`
}

type RecentTransaction struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Amount int64  `json:"amount"`
	Date   string `json:"date"`
}

type MemberDashboardData struct {
	Stats                DashboardStats        `json:"stats"`
	PendingConfirmations []PendingConfirmation `json:"pendingConfirmations"`
	GuarantorRequests    []GuarantorRequest    `json:"guarantorRequests"`
	ActiveLoan           *ActiveLoan           `json:"activeLoan"`
	RecentTransactions   []RecentTransaction   `json:"recentTransactions"`
}

type Notification struct {
	ID          string                 `json:"id"`
	Type        string                 `json:"type,omitempty"`
	Title       string                 `json:"title"`
	Message     string                 `json:"message,omitempty"`
	Description string                 `json:"description"`
	Time        string                 `json:"time"`
	Read        bool                   `json:"read"`
	Data        map[string]interface{} `json:"data,omitempty"`
}

func (r *UserRepository) GetMemberDashboardData(ctx context.Context, userID string) (*MemberDashboardData, error) {
	const statsQuery = `
		SELECT
			COALESCE(a."savingsBalance", 0)::bigint as current_balance,
			COALESCE((
				SELECT SUM(t.amount)::bigint
				FROM transactions t
				WHERE t."userId" = $1 AND t.type = 'DEPOSIT' AND t.status IN ('CONFIRMED', 'PROCESSED')
			), 0) as total_deposited,
			COALESCE((
				SELECT SUM(l."remainingAmount")::bigint
				FROM loans l
				WHERE l."borrowerId" = $1 AND l.status = 'ACTIVE'
			), 0) as loan_balance
		FROM accounts a
		WHERE a."userId" = $1
	`

	// Awaiting the member's confirmation means PROCESSED (rule 4).
	const pendingQuery = `
		SELECT
			t.id::text,
			t.type::text,
			t.amount::bigint,
			t."createdAt"
		FROM transactions t
		WHERE t."userId" = $1
		  AND t.type = 'DEPOSIT'
		  AND t.status = 'PROCESSED'
		ORDER BY t."createdAt" DESC
		LIMIT 5
	`

	const guarantorQuery = `
		SELECT
			l.id::text,
			COALESCE(u."nameEn", ''),
			l."principalAmount"::bigint,
			l."createdAt"
		FROM loans l
		JOIN users u ON u.id = l."borrowerId"
		WHERE l."guarantorId" = $1
		  AND l.status = 'PENDING_GUARANTOR'
		ORDER BY l."createdAt" DESC
		LIMIT 5
	`

	const activeLoanQuery = `
		SELECT
			l.id,
			l."remainingAmount"::bigint,
			l."installmentAmount"::bigint,
			COALESCE(l."installmentStartDate", l."disbursementDate"),
			l."paidInstallments",
			l."totalInstallments"
		FROM loans l
		WHERE l."borrowerId" = $1
		  AND l.status = 'ACTIVE'
		ORDER BY l."updatedAt" DESC
		LIMIT 1
	`

	const recentTxQuery = `
		SELECT
			t.id::text,
			t.type::text,
			t.amount::bigint,
			t."createdAt"
		FROM transactions t
		WHERE t."userId" = $1
		ORDER BY t."createdAt" DESC
		LIMIT 6
	`

	var stats DashboardStats
	var statsErr error
	var maxLoanMultiplier int64
	pendingConfirmations := make([]PendingConfirmation, 0)
	guarantorRequests := make([]GuarantorRequest, 0)
	var activeLoanResult *ActiveLoan
	recentTransactions := make([]RecentTransaction, 0)

	var wg sync.WaitGroup
	wg.Add(6)

	go func() {
		defer wg.Done()
		if err := r.db.QueryRow(ctx, statsQuery, userID).Scan(
			&stats.CurrentBalance,
			&stats.TotalDeposited,
			&stats.LoanBalance,
		); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			// Never answer zeros on error — a silently wrong balance. Only
			// ErrNoRows (approved, no account row yet) means zero.
			statsErr = fmt.Errorf("member dashboard stats for %s: %w", userID, err)
		}
	}()

	go func() {
		defer wg.Done()
		_, maxLoanMultiplier, _ = r.getLoanPolicy(ctx)
	}()

	go func() {
		defer wg.Done()
		pendingRows, err := r.db.Query(ctx, pendingQuery, userID)
		if err != nil {
			return
		}
		defer pendingRows.Close()
		for pendingRows.Next() {
			var item PendingConfirmation
			var createdAt time.Time
			if scanErr := pendingRows.Scan(&item.ID, &item.Type, &item.Amount, &createdAt); scanErr != nil {
				continue
			}
			item.Date = createdAt.Format(time.RFC3339)
			pendingConfirmations = append(pendingConfirmations, item)
		}
	}()

	go func() {
		defer wg.Done()
		guarantorRows, err := r.db.Query(ctx, guarantorQuery, userID)
		if err != nil {
			return
		}
		defer guarantorRows.Close()
		for guarantorRows.Next() {
			var item GuarantorRequest
			var createdAt time.Time
			if scanErr := guarantorRows.Scan(&item.ID, &item.BorrowerName, &item.LoanAmount, &createdAt); scanErr != nil {
				continue
			}
			item.RequestDate = createdAt.Format(time.RFC3339)
			guarantorRequests = append(guarantorRequests, item)
		}
	}()

	go func() {
		defer wg.Done()
		var activeLoan ActiveLoan
		var installmentStart *time.Time
		if err := r.db.QueryRow(ctx, activeLoanQuery, userID).Scan(
			&activeLoan.ID,
			&activeLoan.RemainingAmount,
			&activeLoan.NextInstallment,
			&installmentStart,
			&activeLoan.PaidInstallments,
			&activeLoan.TotalInstallments,
		); err == nil {
			if installmentStart != nil {
				if due, ok := money.NextDueDate(*installmentStart, activeLoan.TotalInstallments, activeLoan.PaidInstallments); ok {
					activeLoan.NextDueDate = due.Format(time.RFC3339)
				}
				activeLoan.MissedInstallments = money.MissedInstallments(
					*installmentStart, time.Now(), activeLoan.TotalInstallments, activeLoan.PaidInstallments,
				)
				activeLoan.IsOverdue = activeLoan.MissedInstallments > 0
			}
			activeLoanResult = &activeLoan
		}
	}()

	go func() {
		defer wg.Done()
		recentRows, err := r.db.Query(ctx, recentTxQuery, userID)
		if err != nil {
			return
		}
		defer recentRows.Close()
		for recentRows.Next() {
			var tx RecentTransaction
			var createdAt time.Time
			if scanErr := recentRows.Scan(&tx.ID, &tx.Type, &tx.Amount, &createdAt); scanErr != nil {
				continue
			}
			tx.Date = createdAt.Format(time.RFC3339)
			recentTransactions = append(recentTransactions, tx)
		}
	}()

	wg.Wait()

	if statsErr != nil {
		return nil, statsErr
	}

	// Derived, never stored (ADR-023) — same call as GetLoanEligibility.
	stats.LoanEligibility = money.MaxLoanAmount(stats.CurrentBalance, maxLoanMultiplier)

	return &MemberDashboardData{
		Stats:                stats,
		PendingConfirmations: pendingConfirmations,
		GuarantorRequests:    guarantorRequests,
		ActiveLoan:           activeLoanResult,
		RecentTransactions:   recentTransactions,
	}, nil
}

func (r *UserRepository) GetNotifications(ctx context.Context, userID, role string) ([]Notification, error) {
	const query = `
		SELECT
			n.id::text,
			n.type::text,
			COALESCE(n.title, ''),
			COALESCE(n.message, ''),
			n."createdAt",
			n."isRead"
		FROM notifications n
		WHERE n."targetUserId" = $1 OR n."targetRole"::text = $2
		ORDER BY n."createdAt" DESC
		LIMIT 50
	`

	rows, err := r.db.Query(ctx, query, userID, strings.ToUpper(strings.TrimSpace(role)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	notifications := make([]Notification, 0)
	for rows.Next() {
		var id, nType, title, message string
		var createdAt time.Time
		var isRead bool
		if scanErr := rows.Scan(&id, &nType, &title, &message, &createdAt, &isRead); scanErr != nil {
			continue
		}

		notifications = append(notifications, Notification{
			ID:          id,
			Type:        nType,
			Title:       title,
			Message:     message,
			Description: message,
			Time:        createdAt.Format(time.RFC3339),
			Read:        isRead,
		})
	}

	return notifications, nil
}

func (r *UserRepository) MarkNotificationRead(ctx context.Context, userID, role, notificationID string) error {
	const query = `
		UPDATE notifications
		SET "isRead" = TRUE, "readAt" = NOW()
		WHERE id = $1 AND ("targetUserId" = $2 OR "targetRole"::text = $3)
	`
	_, err := r.db.Exec(ctx, query, notificationID, userID, strings.ToUpper(strings.TrimSpace(role)))
	return err
}

func (r *UserRepository) MarkAllNotificationsRead(ctx context.Context, userID, role string) error {
	const query = `
		UPDATE notifications
		SET "isRead" = TRUE, "readAt" = NOW()
		WHERE "isRead" = FALSE AND ("targetUserId" = $1 OR "targetRole"::text = $2)
	`
	_, err := r.db.Exec(ctx, query, userID, strings.ToUpper(strings.TrimSpace(role)))
	return err
}

func (r *UserRepository) GetMemberDeposits(ctx context.Context, userID string) (map[string]interface{}, error) {
	const query = `
		SELECT
			t.id::text,
			t.amount::bigint,
			t."createdAt",
			t.status::text,
			COALESCE(processor."nameEn", processor."nameBn", ''),
			COALESCE(t."savingsAfter", 0)::bigint
		FROM transactions t
		LEFT JOIN users processor ON processor.id = t."processedBy"
		WHERE t."userId" = $1
		  AND t.type = 'DEPOSIT'
		ORDER BY t."createdAt" DESC
	`

	rows, err := r.db.Query(ctx, query, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	deposits := make([]map[string]interface{}, 0)
	var totalDeposited int64
	var pendingAmount int64

	for rows.Next() {
		var id, status, processedBy string
		var amount, balanceAfter int64
		var createdAt time.Time
		if scanErr := rows.Scan(&id, &amount, &createdAt, &status, &processedBy, &balanceAfter); scanErr != nil {
			continue
		}

		upperStatus := strings.ToUpper(strings.TrimSpace(status))
		if upperStatus == "CONFIRMED" || upperStatus == "PROCESSED" {
			totalDeposited += amount
		}
		if upperStatus == "PENDING" {
			pendingAmount += amount
		}

		deposit := map[string]interface{}{
			"id":          id,
			"amount":      amount,
			"date":        createdAt.Format(time.RFC3339),
			"status":      upperStatus,
			"processedBy": processedBy,
		}
		if upperStatus == "CONFIRMED" || upperStatus == "PROCESSED" {
			deposit["balanceAfter"] = balanceAfter
		}
		deposits = append(deposits, deposit)
	}

	var currentBalance int64
	_ = r.db.QueryRow(ctx, `
		SELECT COALESCE(a."savingsBalance", 0)::bigint
		FROM accounts a
		WHERE a."userId" = $1
		ORDER BY a."createdAt" DESC
		LIMIT 1
	`, userID).Scan(&currentBalance)

	return map[string]interface{}{
		"deposits":       deposits,
		"totalDeposited": totalDeposited,
		"pendingAmount":  pendingAmount,
		"currentBalance": currentBalance,
	}, nil
}

func (r *UserRepository) GetMemberTransactions(ctx context.Context, userID string) ([]map[string]interface{}, error) {
	const query = `
		SELECT
			t.id::text,
			t.type::text,
			t.amount::bigint,
			t."createdAt",
			COALESCE(t.description, ''),
			COALESCE(t."savingsAfter", t."loanAfter", 0)::bigint,
			COALESCE(processor."nameEn", processor."nameBn", ''),
			t.status::text
		FROM transactions t
		LEFT JOIN users processor ON processor.id = t."processedBy"
		WHERE t."userId" = $1
		ORDER BY t."createdAt" DESC
	`
	rows, err := r.db.Query(ctx, query, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	transactions := make([]map[string]interface{}, 0)
	for rows.Next() {
		var id, txType, description, processedBy, status string
		var amount, balanceAfter int64
		var createdAt time.Time
		if scanErr := rows.Scan(&id, &txType, &amount, &createdAt, &description, &balanceAfter, &processedBy, &status); scanErr != nil {
			continue
		}

		transactions = append(transactions, map[string]interface{}{
			"id":           id,
			"type":         strings.ToUpper(strings.TrimSpace(txType)),
			"amount":       amount,
			"date":         createdAt.Format(time.RFC3339),
			"description":  description,
			"status":       strings.ToUpper(strings.TrimSpace(status)),
			"balanceAfter": balanceAfter,
			"processedBy":  processedBy,
		})
	}
	return transactions, nil
}

func (r *UserRepository) GetMemberLoans(ctx context.Context, userID string) (map[string]interface{}, error) {
	const eligibilityQuery = `
		SELECT
			COALESCE(a."savingsBalance", 0)::bigint
		FROM accounts a
		WHERE a."userId" = $1
		ORDER BY a."createdAt" DESC
		LIMIT 1
	`
	var currentDeposit int64
	_ = r.db.QueryRow(ctx, eligibilityQuery, userID).Scan(&currentDeposit)
	minDepositRequired, maxLoanMultiplier, _ := r.getLoanPolicy(ctx)
	currentDepositBDT := currentDeposit
	maxLoanAmountBDT := money.MaxLoanAmount(currentDepositBDT, maxLoanMultiplier)

	const loanQuery = `
		SELECT
			l.id::text,
			l."principalAmount"::bigint,
			l."remainingAmount"::bigint,
			l."totalInstallments",
			l."paidInstallments",
			l."installmentAmount"::bigint,
			l."disbursementDate",
			l."expectedEndDate",
			COALESCE(l."installmentStartDate", l."disbursementDate"),
			COALESCE(l.purpose, ''),
			l.status::text,
			COALESCE(g."nameEn", '')
		FROM loans l
		LEFT JOIN users g ON g.id = l."guarantorId"
		WHERE l."borrowerId" = $1
		ORDER BY l."createdAt" DESC
	`
	rows, err := r.db.Query(ctx, loanQuery, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var activeLoan map[string]interface{}
	loanHistory := make([]map[string]interface{}, 0)
	for rows.Next() {
		var id, purpose, status, guarantor string
		var principalAmount, remainingAmount, installmentAmount int64
		var totalInstallments, paidInstallments int
		var disbursementDate, expectedEndDate, installmentStart *time.Time
		if scanErr := rows.Scan(
			&id, &principalAmount, &remainingAmount,
			&totalInstallments, &paidInstallments, &installmentAmount,
			&disbursementDate, &expectedEndDate, &installmentStart, &purpose, &status, &guarantor,
		); scanErr != nil {
			// A column-list/Scan mismatch is a bug; never hide it as an empty history.
			return nil, fmt.Errorf("scanning member loan row: %w", scanErr)
		}

		item := map[string]interface{}{
			"id":                id,
			"principalAmount":   principalAmount,
			"remainingAmount":   remainingAmount,
			"totalInstallments": totalInstallments,
			"paidInstallments":  paidInstallments,
			"installmentAmount": installmentAmount,
			"purpose":           purpose,
			"status":            strings.ToUpper(status),
			"guarantor":         guarantor,
		}
		if disbursementDate != nil {
			item["disbursementDate"] = disbursementDate.Format(time.RFC3339)
		}
		if expectedEndDate != nil {
			// The day the LAST instalment is due (not the next one).
			item["expectedEndDate"] = expectedEndDate.Format(time.RFC3339)
		}
		attachLoanSchedule(item, status, installmentStart, totalInstallments, paidInstallments)

		if strings.ToUpper(status) == "ACTIVE" || strings.ToUpper(status) == "APPROVED" {
			if activeLoan == nil {
				activeLoan = item
			}
		} else {
			loanHistory = append(loanHistory, item)
		}
	}

	guarantorRequests := make([]map[string]interface{}, 0)
	guarantorReqQuery := `
		SELECT
			l.id::text,
			COALESCE(b."nameEn", ''),
			l."principalAmount"::bigint,
			l."createdAt"
		FROM loans l
		JOIN users b ON b.id = l."borrowerId"
		WHERE l."guarantorId" = $1
		  AND l.status = 'PENDING_GUARANTOR'
		ORDER BY l."createdAt" DESC
	`
	gRows, gErr := r.db.Query(ctx, guarantorReqQuery, userID)
	if gErr == nil {
		defer gRows.Close()
		for gRows.Next() {
			var id, borrowerName string
			var amount int64
			var requestDate time.Time
			if scanErr := gRows.Scan(&id, &borrowerName, &amount, &requestDate); scanErr != nil {
				continue
			}
			guarantorRequests = append(guarantorRequests, map[string]interface{}{
				"id":           id,
				"borrowerName": borrowerName,
				"loanAmount":   amount,
				"requestDate":  requestDate.Format(time.RFC3339),
			})
		}
	}

	return map[string]interface{}{
		"currentDeposit":     currentDepositBDT,
		"minDepositRequired": minDepositRequired,
		"maxLoanMultiplier":  maxLoanMultiplier,
		"maxLoanAmount":      maxLoanAmountBDT,
		"isEligible":         currentDepositBDT >= minDepositRequired,
		"activeLoan":         activeLoan,
		"loanHistory":        loanHistory,
		"guarantorRequests":  guarantorRequests,
	}, nil
}

func (r *UserRepository) GetMemberProfile(ctx context.Context, userID string) (map[string]interface{}, error) {
	const profileQuery = `
		SELECT
			COALESCE(u."accountNo", ''),
			COALESCE(u."nameEn", ''),
			COALESCE(u."nameBn", ''),
			COALESCE(u."fatherName", ''),
			COALESCE(u."motherName", ''),
			u.phone,
			COALESCE(u.email, ''),
			COALESCE(u."nidNumber", ''),
			u."dateOfBirth",
			u."maritalStatus"::text,
			u.gender::text,
			u."createdAt",
			u.status::text,
			COALESCE(u."avatarUrl", '')
		FROM users u
		WHERE u.id = $1
		LIMIT 1
	`
	var memberID, nameEn, nameBn, fatherName, motherName, phone, email, nidNumber, maritalStatus, gender, status, avatarURL string
	var dob *time.Time
	var createdAt time.Time
	if err := r.db.QueryRow(ctx, profileQuery, userID).Scan(
		&memberID, &nameEn, &nameBn, &fatherName, &motherName, &phone, &email,
		&nidNumber, &dob, &maritalStatus, &gender, &createdAt, &status, &avatarURL,
	); err != nil {
		return nil, err
	}

	const addrQuery = `
		SELECT
			COALESCE(pa."houseNo", ''), COALESCE(pa."roadNo", ''), COALESCE(pa.village, ''),
			COALESCE(pa."union", ''), COALESCE(pa."policeStation", ''), COALESCE(pa.district, ''),
			COALESCE(pra."houseNo", ''), COALESCE(pra."roadNo", ''), COALESCE(pra.village, ''),
			COALESCE(pra."union", ''), COALESCE(pra."policeStation", ''), COALESCE(pra.district, '')
		FROM users u
		LEFT JOIN addresses pa ON pa."userId" = u.id AND pa.type = 'PERMANENT'
		LEFT JOIN addresses pra ON pra."userId" = u.id AND pra.type = 'PRESENT'
		WHERE u.id = $1
	`
	var permAddress, presentAddress MemberProfileAddress
	if err := r.db.QueryRow(ctx, addrQuery, userID).Scan(
		&permAddress.HouseNo, &permAddress.RoadNo, &permAddress.Village, &permAddress.Union, &permAddress.PoliceStation, &permAddress.District,
		&presentAddress.HouseNo, &presentAddress.RoadNo, &presentAddress.Village, &presentAddress.Union, &presentAddress.PoliceStation, &presentAddress.District,
	); err != nil {
		return nil, err
	}

	const nomineeQuery = `
		SELECT
			COALESCE(n.name, ''),
			COALESCE(n.relationship, ''),
			COALESCE(n."nidNumber", ''),
			COALESCE(n.phone, '')
		FROM nominees n
		WHERE n."userId" = $1
		LIMIT 1
	`
	nominee := map[string]interface{}{
		"name":         "",
		"relationship": "",
		"nidNumber":    "",
		"phone":        "",
	}
	var nName, nRel, nNID, nPhone string
	if err := r.db.QueryRow(ctx, nomineeQuery, userID).Scan(&nName, &nRel, &nNID, &nPhone); err == nil {
		nominee = map[string]interface{}{
			"name":         nName,
			"relationship": nRel,
			"nidNumber":    nNID,
			"phone":        nPhone,
		}
	}

	const summaryQuery = `
		SELECT
			COALESCE(a."savingsBalance", 0)::bigint,
			EXISTS(SELECT 1 FROM loans l WHERE l."borrowerId" = $1 AND l.status = 'ACTIVE'),
			EXISTS(SELECT 1 FROM loans l WHERE l."guarantorId" = $1 AND l.status = 'ACTIVE')
		FROM accounts a
		WHERE a."userId" = $1
		ORDER BY a."createdAt" DESC
		LIMIT 1
	`
	var currentBalance int64
	var hasActiveLoan, isGuarantor bool
	_ = r.db.QueryRow(ctx, summaryQuery, userID).Scan(&currentBalance, &hasActiveLoan, &isGuarantor)

	profile := map[string]interface{}{
		"accountNo":        memberID,
		"nameEn":           nameEn,
		"nameBn":           nameBn,
		"fatherName":       fatherName,
		"motherName":       motherName,
		"phone":            phone,
		"email":            email,
		"nidNumber":        nidNumber,
		"dateOfBirth":      "",
		"maritalStatus":    maritalStatus,
		"gender":           gender,
		"permanentAddress": permAddress,
		"presentAddress":   presentAddress,
		"memberSince":      createdAt.Format(time.RFC3339),
		"status":           status,
		"avatarUrl":        avatarURL,
	}
	if dob != nil {
		profile["dateOfBirth"] = dob.Format(time.RFC3339)
	}

	return map[string]interface{}{
		"profile": profile,
		"nominee": nominee,
		"accountSummary": map[string]interface{}{
			"currentBalance": currentBalance,
			"hasActiveLoan":  hasActiveLoan,
			"isGuarantor":    isGuarantor,
		},
	}, nil
}
