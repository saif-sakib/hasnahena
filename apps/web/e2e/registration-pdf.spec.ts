import { test, expect, devices } from '@playwright/test';
import { PrismaClient } from '@prisma/client';
import { readFileSync } from 'node:fs';

import {
  ACCOUNTS,
  assertDisposableDatabase,
  disconnect,
  hasDatabase,
  seedAccounts,
} from './fixtures/accounts';
import { horizontalOverflow, loginAs, waitForContent } from './fixtures/session';
import { PENDING_APPROVAL_PASSWORD_HASH } from '../lib/rejected-application';

const BRANCH_ID = 'RPD';
const ACTIVE_MEMBER_ID = 'ACC-KH-99911';
const PENDING_APP_ID = 'APP-2099-990012';

let prisma: PrismaClient | null = null;
const db = () => (prisma ??= new PrismaClient());

async function cleanupFixtures() {
  assertDisposableDatabase();
  await db().user.deleteMany({
    where: { id: { in: [ACTIVE_MEMBER_ID, PENDING_APP_ID] } },
  });
  await db().branch.deleteMany({ where: { id: BRANCH_ID } });
}

async function seedRegistrationFixtures() {
  await seedAccounts();
  await cleanupFixtures();

  await db().branch.create({
    data: { id: BRANCH_ID, name: 'RegPdf Branch', isActive: true },
  });

  await db().user.create({
    data: {
      id: ACTIVE_MEMBER_ID,
      phone: '01977700011',
      email: 'regpdf-active@journeys.test',
      passwordHash: 'x-not-a-valid-bcrypt-hash',
      role: 'MEMBER',
      status: 'ACTIVE',
      accountNo: ACTIVE_MEMBER_ID,
      formNumber: 'APP-2099-990011',
      nameEn: 'RegPdf Active Member',
      fatherName: 'Md. Rahim',
      motherName: 'Saleha Begum',
      gender: 'FEMALE',
      bloodGroup: 'B+',
      profession: 'Tailor',
      maritalStatus: 'MARRIED',
      childrenCount: 2,
      nidNumber: '8899000011',
      dateOfBirth: new Date('1991-03-14T00:00:00.000Z'),
      approvedAt: new Date('2026-02-01T10:00:00.000Z'),
      approvedBy: ACCOUNTS.ADMIN.id,
      assignedBranchId: BRANCH_ID,
      account: {
        create: { savingsBalance: BigInt(10000), loanBalance: BigInt(0) },
      },
      addresses: {
        create: [
          {
            type: 'PERMANENT',
            houseNo: '14',
            roadNo: '5',
            village: 'Bhekutia',
            union: 'Sadar',
            policeStation: 'Kotwali',
            district: 'Jashore',
          },
          {
            type: 'PRESENT',
            houseNo: '28',
            village: 'Chanchra',
            union: 'Sadar',
            policeStation: 'Kotwali',
            district: 'Jashore',
          },
        ],
      },
      nominee: {
        create: {
          name: 'Karim Uddin',
          relationship: 'Husband',
          nidNumber: '8899000099',
          phone: '01877700011',
        },
      },
      documents: {
        create: [
          {
            type: 'member_photo',
            url: '/images/logo/logo-print.png',
            fileName: 'member-photo.png',
            mimeType: 'image/png',
            size: 1024,
          },
          {
            type: 'nid_front',
            url: '/images/logo/logo-print.png',
            fileName: 'nid-front.png',
            mimeType: 'image/png',
            size: 1024,
          },
        ],
      },
    },
  });

  await db().user.create({
    data: {
      id: PENDING_APP_ID,
      phone: '01977700012',
      email: 'regpdf-pending@journeys.test',
      passwordHash: PENDING_APPROVAL_PASSWORD_HASH,
      preferredLocale: 'en',
      role: 'MEMBER',
      status: 'PENDING',
      formNumber: PENDING_APP_ID,
      nameEn: 'RegPdf Pending Applicant',
      fatherName: 'Abdul Karim',
      motherName: 'Fatema Khatun',
      gender: 'MALE',
      bloodGroup: 'O+',
      profession: 'Farmer',
      maritalStatus: 'UNMARRIED',
      childrenCount: 0,
      nidNumber: '8899000012',
      dateOfBirth: new Date('1994-08-20T00:00:00.000Z'),
      account: {
        create: { savingsBalance: BigInt(0), loanBalance: BigInt(0) },
      },
      addresses: {
        create: [
          {
            type: 'PERMANENT',
            houseNo: '7',
            village: 'Bhekutia',
            union: 'Sadar',
            policeStation: 'Kotwali',
            district: 'Jashore',
          },
          {
            type: 'PRESENT',
            houseNo: '7',
            village: 'Bhekutia',
            union: 'Sadar',
            policeStation: 'Kotwali',
            district: 'Jashore',
          },
        ],
      },
      nominee: {
        create: {
          name: 'Fatema Khatun',
          relationship: 'Mother',
          nidNumber: '8899000088',
          phone: '01777000088',
        },
      },
      documents: {
        create: [
          {
            type: 'member_photo',
            url: '/images/logo/logo-print.png',
            fileName: 'member-photo.png',
            mimeType: 'image/png',
            size: 1024,
          },
        ],
      },
    },
  });
}

const VIEWPORTS = [
  { name: 'phone', size: devices['Pixel 7'].viewport },
  { name: 'desktop', size: { width: 1280, height: 800 } },
] as const;

test.describe('admin registration PDF export', () => {
  test.skip(!hasDatabase(), 'Set DATABASE_URL (scripts/test-stack.sh env) to run this.');

  test.beforeAll(async () => {
    await seedRegistrationFixtures();
  });

  test.afterAll(async () => {
    await cleanupFixtures();
    if (prisma) await prisma.$disconnect();
    await disconnect();
  });

  test('worker does not see the Registration PDF button on member detail', async ({ page }) => {
    await loginAs(page, 'WORKER');
    await waitForContent(page);
    await expect(page.locator('main')).toBeVisible();
    await page.goto(`/dashboard/worker/members/${ACTIVE_MEMBER_ID}`);
    await waitForContent(page);

    await expect(page.getByRole('heading', { name: /RegPdf Active Member/ })).toBeVisible();
    await expect(page.getByRole('button', { name: /Registration PDF/i })).toHaveCount(0);
  });

  for (const viewport of VIEWPORTS) {
    for (const locale of ['en', 'bn'] as const) {
      test(`admin downloads registration PDFs cleanly on ${viewport.name} (${locale})`, async ({
        page,
      }) => {
        await page.setViewportSize(viewport.size);
        await loginAs(page, 'ADMIN', locale);
        await waitForContent(page);
        await expect(page.locator('main')).toBeVisible();

        const btnLabel = locale === 'bn' ? 'নিবন্ধন পিডিএফ' : 'Registration PDF';

        // 1. Member detail screen
        const memberUrl =
          locale === 'en'
            ? `/dashboard/admin/members/${ACTIVE_MEMBER_ID}`
            : `/bn/dashboard/admin/members/${ACTIVE_MEMBER_ID}`;
        await page.goto(memberUrl);
        await waitForContent(page);
        await expect(page.getByRole('heading', { name: /RegPdf Active Member/ })).toBeVisible();
        expect(await horizontalOverflow(page)).toBeLessThanOrEqual(1);

        const memberBtn = page.getByRole('button', { name: btnLabel });
        await expect(memberBtn).toBeVisible();

        const [memberDownload] = await Promise.all([
          page.waitForEvent('download'),
          memberBtn.click(),
        ]);
        expect(memberDownload.suggestedFilename()).toBe(
          `Member-Registration-${ACTIVE_MEMBER_ID}.pdf`,
        );
        const memberPdfPath = await memberDownload.path();
        expect(memberPdfPath).toBeTruthy();
        expect(readFileSync(memberPdfPath!).subarray(0, 5).toString('ascii')).toBe('%PDF-');

        // 2. Approvals queue -> pending registration row
        const approvalsUrl =
          locale === 'en' ? '/dashboard/admin/approvals' : '/bn/dashboard/admin/approvals';
        await page.goto(approvalsUrl);
        await waitForContent(page);

        const row = page.locator('tr', { hasText: 'RegPdf Pending Applicant' });
        await expect(row).toBeVisible();
        await row.getByRole('button', { name: 'Expand details' }).click();

        const pendingBtn = page.getByRole('button', { name: btnLabel });
        await expect(pendingBtn).toBeVisible();
        expect(await horizontalOverflow(page)).toBeLessThanOrEqual(1);

        const [pendingDownload] = await Promise.all([
          page.waitForEvent('download'),
          pendingBtn.click(),
        ]);
        expect(pendingDownload.suggestedFilename()).toBe(
          `Member-Registration-${PENDING_APP_ID}.pdf`,
        );
        const pendingPdfPath = await pendingDownload.path();
        expect(pendingPdfPath).toBeTruthy();
        expect(readFileSync(pendingPdfPath!).subarray(0, 5).toString('ascii')).toBe('%PDF-');
      });
    }
  }
});
