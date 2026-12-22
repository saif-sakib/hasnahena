//go:build integration

package repositories

import (
	"context"
	"testing"
	"time"
)

func TestYearlyReportRunsInSingleQuery(t *testing.T) {
	_ = newTestRepo(t)
	repo, tracer := tracedRepo(t)
	ctx := context.Background()

	member := seedMember(t, "qe-rpt-m", "ACC-KH-99001", 0)

	type seedTxn struct {
		id      string
		txType  string
		amount  int64
		status  string
		created time.Time
	}
	txns := []seedTxn{
		{"QE-TXN-JAN-DEP", "DEPOSIT", 5000, "CONFIRMED", time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)},
		{"QE-TXN-MAR-DEP", "DEPOSIT", 3000, "CONFIRMED", time.Date(2026, 3, 10, 10, 0, 0, 0, time.UTC)},
		{"QE-TXN-MAR-WDR", "WITHDRAWAL", 1200, "CONFIRMED", time.Date(2026, 3, 20, 10, 0, 0, 0, time.UTC)},
		{"QE-TXN-DEC-DIS", "LOAN_DISBURSEMENT", 10000, "CONFIRMED", time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)},
		{"QE-TXN-DEC-REP", "LOAN_REPAYMENT", 2500, "CONFIRMED", time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)},
		// PENDING rows (rule 6a) and prior-year rows must not leak into 2026 confirmed totals.
		{"QE-TXN-MAR-PEND", "DEPOSIT", 99999, "PENDING", time.Date(2026, 3, 25, 10, 0, 0, 0, time.UTC)},
		{"QE-TXN-PREV-YR", "DEPOSIT", 88888, "CONFIRMED", time.Date(2025, 12, 31, 23, 59, 59, 0, time.UTC)},
	}
	for _, tx := range txns {
		if _, err := testPool.Exec(ctx, `
			INSERT INTO transactions (id, type, amount, description, status, "createdAt", "userId")
			VALUES ($1, $2::"TransactionType", $3, 'report seed', $4::"TransactionStatus", $5, $6)
		`, tx.id, tx.txType, tx.amount, tx.status, tx.created, member); err != nil {
			t.Fatalf("seed transaction %s: %v", tx.id, err)
		}
	}

	tracer.reset()
	report, err := repo.GetYearlyReport(ctx, 2026)
	if err != nil {
		t.Fatalf("GetYearlyReport failed: %v", err)
	}
	if got := tracer.count(); got != 1 {
		t.Fatalf("GetYearlyReport ran %d SQL queries, want 1:\n%v", got, tracer.sql())
	}

	summary, ok := report["summary"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing summary map: %#v", report["summary"])
	}
	if summary["totalDeposits"] != int64(8000) {
		t.Errorf("summary totalDeposits = %v, want 8000", summary["totalDeposits"])
	}
	if summary["totalWithdrawals"] != int64(1200) {
		t.Errorf("summary totalWithdrawals = %v, want 1200", summary["totalWithdrawals"])
	}
	if summary["loansDisbursed"] != int64(10000) {
		t.Errorf("summary loansDisbursed = %v, want 10000", summary["loansDisbursed"])
	}
	if summary["loansRecovered"] != int64(2500) {
		t.Errorf("summary loansRecovered = %v, want 2500", summary["loansRecovered"])
	}
	if summary["netSavings"] != int64(6800) {
		t.Errorf("summary netSavings = %v, want 6800", summary["netSavings"])
	}

	months, ok := report["monthlyBreakdown"].([]map[string]interface{})
	if !ok || len(months) != 12 {
		t.Fatalf("monthlyBreakdown length = %d, want 12", len(months))
	}
	if months[0]["month"] != 1 || months[0]["totalDeposits"] != int64(5000) {
		t.Errorf("january = %#v, want month=1 totalDeposits=5000", months[0])
	}
	if months[1]["month"] != 2 || months[1]["totalDeposits"] != int64(0) {
		t.Errorf("february = %#v, want empty zeroes", months[1])
	}
	if months[2]["totalDeposits"] != int64(3000) || months[2]["totalWithdrawals"] != int64(1200) || months[2]["netSavings"] != int64(1800) {
		t.Errorf("march = %#v, want deposits=3000 withdrawals=1200 netSavings=1800", months[2])
	}
	if months[11]["loansDisbursed"] != int64(10000) || months[11]["loansRecovered"] != int64(2500) {
		t.Errorf("december = %#v, want disbursed=10000 recovered=2500", months[11])
	}

	mar, err := repo.GetMonthlyReport(ctx, 2026, 3)
	if err != nil {
		t.Fatalf("GetMonthlyReport(2026, 3): %v", err)
	}
	if mar["totalDeposits"] != int64(3000) || mar["totalWithdrawals"] != int64(1200) || mar["netSavings"] != int64(1800) {
		t.Errorf("GetMonthlyReport(2026, 3) = %#v", mar)
	}

	invalidMonth, err := repo.GetMonthlyReport(ctx, 2026, 13)
	if err != nil {
		t.Fatalf("GetMonthlyReport(2026, 13): %v", err)
	}
	if invalidMonth["totalDeposits"] != int64(0) {
		t.Errorf("month 13 = %#v, want zeroed map", invalidMonth)
	}
}

func TestLoanPolicyRunsInSingleQuery(t *testing.T) {
	_ = newTestRepo(t)
	repo, tracer := tracedRepo(t)
	ctx := context.Background()

	setConfig(t, "loan.minDepositForLoan", "12500")
	setConfig(t, "loan.maxLoanMultiplier", "7")
	setConfig(t, "loan.maxInstallmentMonths", "36")

	tracer.reset()
	minDep, mult, months := repo.getLoanPolicy(ctx)
	if got := tracer.count(); got != 1 {
		t.Fatalf("getLoanPolicy ran %d SQL queries, want 1:\n%v", got, tracer.sql())
	}
	if minDep != 12500 || mult != 7 || months != 36 {
		t.Fatalf("getLoanPolicy = (%d, %d, %d), want (12500, 7, 36)", minDep, mult, months)
	}

	setConfig(t, "loan.minDepositForLoan", "-5")
	setConfig(t, "loan.maxLoanMultiplier", "0")
	minDep, mult, months = repo.getLoanPolicy(ctx)
	if minDep != 8000 || mult != 5 || months != 36 {
		t.Fatalf("getLoanPolicy fallback = (%d, %d, %d), want (8000, 5, 36)", minDep, mult, months)
	}
}

func TestParallelReadsSafeOnSingleConnectionPool(t *testing.T) {
	// tracedRepo uses MaxConns=1, proving concurrent goroutines close rows before waiting.
	_ = newTestRepo(t)
	repo, _ := tracedRepo(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	borrower := seedMember(t, "qe-par-b", "ACC-KH-99010", 25000)
	borrower2 := seedMember(t, "qe-par-b2", "ACC-KH-99012", 15000)
	guarantor := seedMember(t, "qe-par-g", "ACC-KH-99011", 40000)
	_ = seedStaff(t, "qe-par-w", "WORKER")
	_ = seedStaff(t, "qe-par-a", "ADMIN")

	seedLoanBehindBy(t, borrower, guarantor, 12000, 1)
	pendingLoan := seedLoanBehindBy(t, borrower2, guarantor, 10000, 0)
	setLoanStatus(t, pendingLoan, "PENDING_APPROVAL")
	fileWithdrawalRequest(t, borrower, 1000, 0)

	if _, err := testPool.Exec(ctx, `
		INSERT INTO transactions (id, type, amount, description, status, "createdAt", "userId")
		VALUES
			('QE-PAR-DEP-PROC', 'DEPOSIT', 2000, 'processed deposit', 'PROCESSED', NOW(), $1),
			('QE-PAR-DEP-CONF', 'DEPOSIT', 25000, 'confirmed deposit', 'CONFIRMED', NOW(), $1)
	`, borrower); err != nil {
		t.Fatalf("seed borrower deposits: %v", err)
	}

	if _, err := testPool.Exec(ctx, `
		INSERT INTO users (id, email, phone, "passwordHash", role, status,
			"nameEn", "fatherName", "motherName", gender, "maritalStatus", "childrenCount",
			"createdAt", "updatedAt")
		VALUES ('qe-par-pending', 'qe-par-pending@test.local', '01799998888', 'x', 'MEMBER', 'PENDING',
			'Pending Applicant', 'Father', 'Mother', 'MALE', 'MARRIED', 0, NOW(), NOW())
	`); err != nil {
		t.Fatalf("seed pending registration: %v", err)
	}

	memberData, err := repo.GetMemberDashboardData(ctx, borrower)
	if err != nil {
		t.Fatalf("GetMemberDashboardData failed: %v", err)
	}
	if memberData.Stats.CurrentBalance != 25000 || memberData.ActiveLoan == nil {
		t.Fatalf("unexpected member dashboard data: stats=%+v activeLoan=%v", memberData.Stats, memberData.ActiveLoan)
	}
	if len(memberData.PendingConfirmations) != 1 || len(memberData.RecentTransactions) < 2 {
		t.Fatalf("unexpected member dashboard lists: pending=%d recent=%d",
			len(memberData.PendingConfirmations), len(memberData.RecentTransactions))
	}

	workerDetail, err := repo.GetMemberDetailForWorker(ctx, borrower)
	if err != nil {
		t.Fatalf("GetMemberDetailForWorker failed: %v", err)
	}
	memberMap, _ := workerDetail["member"].(map[string]interface{})
	pendingWithdrawals, _ := memberMap["pendingWithdrawals"].([]map[string]interface{})
	if memberMap["id"] != borrower || len(pendingWithdrawals) != 1 {
		t.Fatalf("unexpected worker member detail: id=%v pendingWithdrawals=%d", memberMap["id"], len(pendingWithdrawals))
	}

	pendingApprovals, err := repo.GetPendingApprovals(ctx, true)
	if err != nil {
		t.Fatalf("GetPendingApprovals failed: %v", err)
	}
	regReqs, _ := pendingApprovals["registrationRequests"].([]map[string]interface{})
	loanReqs, _ := pendingApprovals["loanRequests"].([]map[string]interface{})
	txReqs, _ := pendingApprovals["transactionRequests"].([]map[string]interface{})
	if len(regReqs) != 1 || len(loanReqs) != 1 || len(txReqs) != 1 {
		t.Fatalf("unexpected pending approvals: regs=%d loans=%d txns=%d", len(regReqs), len(loanReqs), len(txReqs))
	}

	adminDash, err := repo.GetAdminDashboard(ctx)
	if err != nil {
		t.Fatalf("GetAdminDashboard failed: %v", err)
	}
	statsMap, _ := adminDash["stats"].(map[string]interface{})
	if statsMap["activeLoanCount"].(int64) < 1 {
		t.Fatalf("unexpected admin stats: %+v", statsMap)
	}

	perfReport, err := repo.GetLoanPerformanceReport(ctx)
	if err != nil {
		t.Fatalf("GetLoanPerformanceReport failed: %v", err)
	}
	if perfReport["activeCount"].(int) < 1 {
		t.Fatalf("unexpected loan performance report: %+v", perfReport)
	}
}
