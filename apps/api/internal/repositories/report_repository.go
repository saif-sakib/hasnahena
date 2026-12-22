package repositories

// Aggregate reporting. Read-only, admin-gated at the router (SEC-02).

import (
	"context"
	"sync"
	"time"
)

func (r *UserRepository) GetMonthlyReport(ctx context.Context, year, month int) (map[string]interface{}, error) {
	if month > 12 {
		return map[string]interface{}{
			"year":             year,
			"month":            month,
			"totalDeposits":    int64(0),
			"totalWithdrawals": int64(0),
			"loansDisbursed":   int64(0),
			"loansRecovered":   int64(0),
			"netSavings":       int64(0),
		}, nil
	}

	var start, end time.Time
	if month > 0 {
		start = time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
		end = start.AddDate(0, 1, 0)
	} else {
		start = time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
		end = start.AddDate(1, 0, 0)
	}

	// CONFIRMED only (rule 6a). Half-open UTC bounds stay index-friendly on "createdAt".
	const query = `
		SELECT
			COALESCE(SUM(CASE WHEN t.type = 'DEPOSIT' THEN t.amount ELSE 0 END)::bigint, 0) as total_deposits,
			COALESCE(SUM(CASE WHEN t.type = 'WITHDRAWAL' THEN t.amount ELSE 0 END)::bigint, 0) as total_withdrawals,
			COALESCE(SUM(CASE WHEN t.type = 'LOAN_DISBURSEMENT' THEN t.amount ELSE 0 END)::bigint, 0) as loans_disbursed,
			COALESCE(SUM(CASE WHEN t.type = 'LOAN_REPAYMENT' THEN t.amount ELSE 0 END)::bigint, 0) as loans_recovered
		FROM transactions t
		WHERE t.status = 'CONFIRMED'
		  AND t."createdAt" >= $1
		  AND t."createdAt" < $2
	`

	var totalDeposits, totalWithdrawals, loansDisbursed, loansRecovered int64

	if err := r.db.QueryRow(ctx, query, start, end).Scan(
		&totalDeposits, &totalWithdrawals, &loansDisbursed, &loansRecovered); err != nil {
		return nil, err
	}

	return map[string]interface{}{
		"year":             year,
		"month":            month,
		"totalDeposits":    totalDeposits,
		"totalWithdrawals": totalWithdrawals,
		"loansDisbursed":   loansDisbursed,
		"loansRecovered":   loansRecovered,
		"netSavings":       (totalDeposits - totalWithdrawals),
	}, nil
}

func (r *UserRepository) GetYearlyReport(ctx context.Context, year int) (map[string]interface{}, error) {
	start := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(1, 0, 0)

	// Single CONFIRMED aggregation grouped by month; summary totals roll up in Go.
	const query = `
		SELECT
			EXTRACT(MONTH FROM t."createdAt")::int as month,
			COALESCE(SUM(CASE WHEN t.type = 'DEPOSIT' THEN t.amount ELSE 0 END)::bigint, 0) as total_deposits,
			COALESCE(SUM(CASE WHEN t.type = 'WITHDRAWAL' THEN t.amount ELSE 0 END)::bigint, 0) as total_withdrawals,
			COALESCE(SUM(CASE WHEN t.type = 'LOAN_DISBURSEMENT' THEN t.amount ELSE 0 END)::bigint, 0) as loans_disbursed,
			COALESCE(SUM(CASE WHEN t.type = 'LOAN_REPAYMENT' THEN t.amount ELSE 0 END)::bigint, 0) as loans_recovered
		FROM transactions t
		WHERE t.status = 'CONFIRMED'
		  AND t."createdAt" >= $1
		  AND t."createdAt" < $2
		GROUP BY 1
	`

	rows, err := r.db.Query(ctx, query, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type monthTotals struct {
		deposits    int64
		withdrawals int64
		disbursed   int64
		recovered   int64
	}
	var byMonth [13]monthTotals
	var yearlyDeposits, yearlyWithdrawals, yearlyDisbursed, yearlyRecovered int64

	for rows.Next() {
		var m int
		var t monthTotals
		if err := rows.Scan(&m, &t.deposits, &t.withdrawals, &t.disbursed, &t.recovered); err != nil {
			return nil, err
		}
		if m >= 1 && m <= 12 {
			byMonth[m] = t
			yearlyDeposits += t.deposits
			yearlyWithdrawals += t.withdrawals
			yearlyDisbursed += t.disbursed
			yearlyRecovered += t.recovered
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	monthlyBreakdown := make([]map[string]interface{}, 0, 12)
	for m := 1; m <= 12; m++ {
		t := byMonth[m]
		monthlyBreakdown = append(monthlyBreakdown, map[string]interface{}{
			"year":             year,
			"month":            m,
			"totalDeposits":    t.deposits,
			"totalWithdrawals": t.withdrawals,
			"loansDisbursed":   t.disbursed,
			"loansRecovered":   t.recovered,
			"netSavings":       (t.deposits - t.withdrawals),
		})
	}

	yearlyData := map[string]interface{}{
		"year":             year,
		"month":            0,
		"totalDeposits":    yearlyDeposits,
		"totalWithdrawals": yearlyWithdrawals,
		"loansDisbursed":   yearlyDisbursed,
		"loansRecovered":   yearlyRecovered,
		"netSavings":       (yearlyDeposits - yearlyWithdrawals),
	}

	return map[string]interface{}{
		"year":             year,
		"summary":          yearlyData,
		"monthlyBreakdown": monthlyBreakdown,
	}, nil
}

func (r *UserRepository) GetLoanPerformanceReport(ctx context.Context) (map[string]interface{}, error) {
	const query = `
		SELECT
			COUNT(*)::int as total_loans,
			COALESCE(AVG("principalAmount")::bigint, 0) as avg_loan_amount,
			COALESCE(SUM(CASE WHEN status = 'DEFAULTED' THEN 1 ELSE 0 END)::int, 0) as defaulted_count,
			COALESCE(SUM(CASE WHEN status = 'COMPLETED' THEN 1 ELSE 0 END)::int, 0) as completed_count,
			COALESCE(SUM(CASE WHEN status = 'ACTIVE' THEN 1 ELSE 0 END)::int, 0) as active_count
		FROM loans
		WHERE status IN ('ACTIVE', 'COMPLETED', 'DEFAULTED')
	`

	var totalLoans, defaultedCount, completedCount, activeCount int
	var avgLoanAmount int64
	var queryErr error
	var loanStats map[string]interface{}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		queryErr = r.db.QueryRow(ctx, query).Scan(&totalLoans, &avgLoanAmount, &defaultedCount, &completedCount, &activeCount)
	}()
	go func() {
		defer wg.Done()
		loanStats, _ = r.GetLoanStats(ctx)
	}()
	wg.Wait()

	if queryErr != nil {
		return nil, queryErr
	}

	var defaultRate float64 = 0
	if totalLoans > 0 {
		defaultRate = float64(defaultedCount) / float64(totalLoans)
		defaultRate = float64(int(defaultRate*10)) / 10
	}

	return map[string]interface{}{
		"totalLoans":     totalLoans,
		"avgLoanAmount":  avgLoanAmount,
		"defaultedCount": defaultedCount,
		"completedCount": completedCount,
		"activeCount":    activeCount,
		"defaultRate":    defaultRate,
		"recoveryRate":   loanStats["recoveryRate"],
		"totalDisbursed": loanStats["totalDisbursed"],
		"totalRecovered": loanStats["totalRecovered"],
	}, nil
}

// ==================== PROFILE MANAGEMENT ====================
