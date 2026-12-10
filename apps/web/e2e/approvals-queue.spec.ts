import { test, expect, devices } from "@playwright/test";
import { PrismaClient } from "@prisma/client";

import { loginAs, waitForContent, horizontalOverflow } from "./fixtures/session";
import {
  seedAccounts,
  disconnect,
  ACCOUNTS,
  assertDisposableDatabase,
} from "./fixtures/accounts";

/**
 * The approvals queue: the sidebar light (shares the screen's SWR key, so it
 * goes out at once), confirmation before money moves, and the submitted time.
 */

const PENDING_ID = "DEP-2099-900001";
const PENDING_AMOUNT = 4_500;

let prisma: PrismaClient | null = null;
const db = () => (prisma ??= new PrismaClient());

async function seedPendingDeposit() {
  assertDisposableDatabase();
  await db().transaction.deleteMany({ where: { id: PENDING_ID } });
  await db().transaction.create({
    data: {
      // The id IS the receipt number (ADR-044). Year 2099 so this can never
      // collide with a number `nextDocumentNumber` would really issue.
      id: PENDING_ID,
      type: "DEPOSIT",
      status: "PENDING",
      amount: BigInt(PENDING_AMOUNT),
      description: "e2e pending deposit",
      userId: ACCOUNTS.MEMBER.id,
      createdAt: new Date(),
    },
  });
}

async function clearPendingDeposit() {
  await db().transaction.deleteMany({ where: { id: PENDING_ID } });
}

test.describe("the approvals queue", () => {
  test.beforeAll(async () => {
    await seedAccounts();
  });

  test.beforeEach(async () => {
    await seedPendingDeposit();
  });

  test.afterAll(async () => {
    await clearPendingDeposit();
    if (prisma) await prisma.$disconnect();
    await disconnect();
  });

  test("the sidebar shows a light while something is waiting, and it goes out when the queue clears", async ({
    page,
  }) => {
    await loginAs(page, "ADMIN");

    const light = page.getByRole("status", { name: /pending approvals/i });
    await expect(
      light,
      "no light on the sidebar with an item waiting",
    ).toBeVisible();

    // By href, not by name: the light contributes its own label to the link's
    // accessible name, so an exact name match breaks the moment the badge works.
    await page.locator('a[href$="/dashboard/admin/approvals"]').first().click();
    await expect(page).toHaveURL(/\/dashboard\/admin\/approvals/);

    // A marker that does not survive a reload, so the assertion at the end is
    // about a live update rather than a page that happened to come back empty.
    await page.evaluate(() => {
      (window as unknown as { __noReload?: boolean }).__noReload = true;
    });

    // An admin lands on the Registration tab; the seeded item is a deposit.
    await page.getByRole("button", { name: /^Deposit/ }).click();

    const row = page.locator("tr", {
      hasText: PENDING_AMOUNT.toLocaleString("en-GB"),
    });
    await expect(row.first()).toBeVisible();

    // The submitted time, not only the date.
    await expect(
      row.first(),
      "the row shows no time — only a date, which cannot order two requests from one day",
    ).toContainText(/\d{2}:\d{2}/);

    // Approving must ask first.
    await row.first().getByRole("button").last().click();
    const dialog = page.getByRole("dialog");
    await expect(
      dialog,
      "approving acted on the first press, with no confirmation",
    ).toBeVisible();
    await expect(dialog).toContainText(/Approve this request\?/i);
    await expect(dialog).toContainText(ACCOUNTS.MEMBER.accountNo);

    // Cancelling must leave it alone.
    await dialog.getByRole("button", { name: /^Cancel$/i }).click();
    await expect(dialog).toBeHidden();
    await expect(
      row.first(),
      "cancelling the dialog still acted on the request",
    ).toBeVisible();

    // Confirming clears it.
    await row.first().getByRole("button").last().click();
    await page
      .getByRole("dialog")
      .getByRole("button", { name: /^Approve$/i })
      .click();

    await expect(
      light,
      "the light did not go out after the queue emptied",
    ).toBeHidden({
      timeout: 20_000,
    });

    expect(
      await page.evaluate(
        () =>
          (window as unknown as { __noReload?: boolean }).__noReload === true,
      ),
      "the page reloaded, so this proves nothing about a live update",
    ).toBe(true);
  });
});

const LOAN_IDS = ["LOAN-2099-900001", "LOAN-2099-900002"] as const;
const LOAN_AMOUNT = 15_000;
const LOAN_INSTALLMENTS = 12;
const LOAN_INSTALLMENT_AMOUNT = 1_250;
const LOAN_PURPOSE = "Small business inventory expansion";

async function clearSeededLoans() {
  assertDisposableDatabase();
  await db().transaction.deleteMany({
    where: { loanId: { in: [...LOAN_IDS] } },
  });
  await db().loan.deleteMany({
    where: { id: { in: [...LOAN_IDS] } },
  });
  await db().account.updateMany({
    where: { userId: ACCOUNTS.MEMBER.id },
    data: { loanBalance: BigInt(0) },
  });
}

async function seedPendingLoan(loanId: string) {
  assertDisposableDatabase();
  await db().loan.create({
    data: {
      id: loanId,
      borrowerId: ACCOUNTS.MEMBER.id,
      principalAmount: BigInt(LOAN_AMOUNT),
      remainingAmount: BigInt(LOAN_AMOUNT),
      totalInstallments: LOAN_INSTALLMENTS,
      installmentAmount: BigInt(LOAN_INSTALLMENT_AMOUNT),
      paidInstallments: 0,
      purpose: LOAN_PURPOSE,
      applicationFee: BigInt(0),
      status: "PENDING_APPROVAL",
      createdAt: new Date(),
    },
  });
}

test.describe("loan request approvals", () => {
  test.beforeAll(async () => {
    await seedAccounts();
  });

  test.beforeEach(async () => {
    await clearSeededLoans();
  });

  test.afterAll(async () => {
    await clearSeededLoans();
    if (prisma) await prisma.$disconnect();
    await disconnect();
  });

  test("admin approves a pending loan request and clears the sidebar light", async ({
    page,
  }) => {
    await seedPendingLoan(LOAN_IDS[0]);
    await loginAs(page, "ADMIN");

    const light = page.getByRole("status", { name: /pending approvals/i });
    await expect(
      light,
      "no light on the sidebar with a pending loan request waiting",
    ).toBeVisible();

    await page.locator('a[href$="/dashboard/admin/approvals"]').first().click();
    await expect(page).toHaveURL(/\/dashboard\/admin\/approvals/);

    await page.evaluate(() => {
      (window as unknown as { __noReload?: boolean }).__noReload = true;
    });

    await page.getByRole("button", { name: /^Loan Requests/ }).click();

    const row = page
      .locator("tr", { hasText: LOAN_IDS[0] })
      .filter({ has: page.getByRole("button", { name: /Approve loan request/i }) });
    await expect(row).toBeVisible();
    await expect(row).toContainText(ACCOUNTS.MEMBER.accountNo);
    await expect(row).toContainText(LOAN_AMOUNT.toLocaleString("en-GB"));
    await expect(row).toContainText(/\d{2}:\d{2}/);

    await row.getByRole("button", { name: /Expand loan details/i }).click();
    await expect(page.getByText(LOAN_PURPOSE)).toBeVisible();

    // Approving must ask first.
    await row.getByRole("button", { name: /Approve loan request/i }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toBeVisible();
    await expect(dialog).toContainText(/Approve and disburse this loan\?/i);
    await expect(dialog).toContainText(LOAN_IDS[0]);
    await expect(dialog).toContainText(ACCOUNTS.MEMBER.accountNo);

    // Cancelling leaves it pending.
    await dialog.getByRole("button", { name: /^Cancel$/i }).click();
    await expect(dialog).toBeHidden();
    await expect(row).toBeVisible();

    // Confirming activates and disburses.
    await row.getByRole("button", { name: /Approve loan request/i }).click();
    await page
      .getByRole("dialog")
      .getByRole("button", { name: /^Approve & Disburse$/i })
      .click();

    await expect(row).toBeHidden({ timeout: 20_000 });
    await expect(
      light,
      "the light did not go out after the loan queue emptied",
    ).toBeHidden({ timeout: 20_000 });

    expect(
      await page.evaluate(
        () =>
          (window as unknown as { __noReload?: boolean }).__noReload === true,
      ),
      "the page reloaded instead of updating live",
    ).toBe(true);

    const updatedLoan = await db().loan.findUnique({
      where: { id: LOAN_IDS[0] },
      select: { status: true },
    });
    expect(updatedLoan?.status).toBe("ACTIVE");

    const updatedAccount = await db().account.findUnique({
      where: { userId: ACCOUNTS.MEMBER.id },
      select: { loanBalance: true },
    });
    expect(updatedAccount?.loanBalance).toBe(BigInt(LOAN_AMOUNT));
  });

  test("admin rejects a pending loan request with a reason", async ({
    page,
  }) => {
    await seedPendingLoan(LOAN_IDS[1]);
    await loginAs(page, "ADMIN");

    await page.locator('a[href$="/dashboard/admin/approvals"]').first().click();
    await expect(page).toHaveURL(/\/dashboard\/admin\/approvals/);

    await page.getByRole("button", { name: /^Loan Requests/ }).click();

    const row = page.locator("tr", { hasText: LOAN_IDS[1] });
    await expect(row).toBeVisible();

    await row.getByRole("button", { name: /Reject loan request/i }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toBeVisible();
    await expect(dialog).toContainText(/Reject this loan request\?/i);

    await dialog
      .locator("#loan-reject-reason")
      .fill("Insufficient repayment capacity");
    await dialog.getByRole("button", { name: /^Reject Loan$/i }).click();

    await expect(dialog).toBeHidden({ timeout: 20_000 });
    await expect(row).toBeHidden({ timeout: 20_000 });

    const rejectedLoan = await db().loan.findUnique({
      where: { id: LOAN_IDS[1] },
      select: { status: true },
    });
    expect(rejectedLoan?.status).toBe("REJECTED");

    const account = await db().account.findUnique({
      where: { userId: ACCOUNTS.MEMBER.id },
      select: { loanBalance: true },
    });
    expect(account?.loanBalance).toBe(BigInt(0));
  });

  test("worker does not see the Loan Requests tab or sidebar badge for a pending loan", async ({
    page,
  }) => {
    await seedPendingLoan(LOAN_IDS[0]);
    await loginAs(page, "WORKER");

    await expect(
      page.getByRole("status", { name: /pending approvals/i }),
    ).toBeHidden();

    await page
      .locator('a[href$="/dashboard/worker/approvals"]')
      .first()
      .click();
    await expect(page).toHaveURL(/\/dashboard\/worker\/approvals/);
    await waitForContent(page);

    await expect(
      page.getByRole("button", { name: /^Loan Requests/ }),
    ).toHaveCount(0);
  });

  test.describe("phone layout (412 px) in EN and BN", () => {
    test.use({ viewport: devices["Pixel 7"].viewport });

    for (const locale of ["en", "bn"] as const) {
      test(`renders Loan Requests queue and confirm dialog cleanly at 412 px (${locale})`, async ({
        page,
      }) => {
        await seedPendingLoan(LOAN_IDS[0]);
        await loginAs(page, "ADMIN", locale);
        await page.goto(
          locale === "en"
            ? "/dashboard/admin/approvals"
            : "/bn/dashboard/admin/approvals",
        );
        await waitForContent(page);

        const tabPattern =
          locale === "bn" ? /^ঋণ আবেদন/ : /^Loan Requests/;
        await page.getByRole("button", { name: tabPattern }).click();

        const approvePattern =
          locale === "bn"
            ? /ঋণ আবেদন অনুমোদন করুন/
            : /Approve loan request/i;
        const row = page
          .locator("tr", { hasText: LOAN_IDS[0] })
          .filter({ has: page.getByRole("button", { name: approvePattern }) });
        await expect(row).toBeVisible();
        expect(await horizontalOverflow(page)).toBeLessThanOrEqual(1);

        const expandPattern =
          locale === "bn"
            ? /ঋণের বিস্তারিত দেখুন/
            : /Expand loan details/i;
        await row.getByRole("button", { name: expandPattern }).click();
        await expect(page.getByText(LOAN_PURPOSE)).toBeVisible();
        expect(await horizontalOverflow(page)).toBeLessThanOrEqual(1);

        await row.getByRole("button", { name: approvePattern }).click();
        const dialog = page.getByRole("dialog");
        await expect(dialog).toBeVisible();
        await expect(dialog).toContainText(LOAN_IDS[0]);
        expect(await horizontalOverflow(page)).toBeLessThanOrEqual(1);
      });
    }
  });
});
