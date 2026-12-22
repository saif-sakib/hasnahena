'use client';

import { useMemo, useRef, useState } from 'react';
import { useTranslations, useLocale } from 'next-intl';
import useSWR from 'swr';
import {
  Wallet,
  ArrowUpRight,
  Download,
  PlusCircle,
  CalendarClock,
  Loader2,
  X,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Textarea } from '@/components/ui/textarea';
import { apiPost } from '@/lib/api';
import { fetchSettings } from '@/lib/settings-client';
import { useApiAll, useRedirectOnUnauthorized } from '@/lib/use-api';
import { formatCurrency, parseWholeTaka } from '@/lib/utils';

type DepositStatus = 'PENDING' | 'PROCESSED' | 'CONFIRMED' | 'DISPUTED' | 'REJECTED';

interface Deposit {
  id: string;
  amount: number;
  date: string;
  status: DepositStatus;
  processedBy?: string;
  balanceAfter?: number;
  notes?: string;
}

interface MemberProfileResponse {
  profile?: {
    accountNo?: string;
    nameEn?: string;
    phone?: string;
  };
  accountSummary?: {
    currentBalance?: number;
  };
}

function getAccountNoForDisplay(profile: MemberProfileResponse | null): string {
  return profile?.profile?.accountNo?.trim() || 'N/A';
}

function getMemberDisplayName(profile: MemberProfileResponse | null): string {
  return profile?.profile?.nameEn?.trim() || 'N/A';
}

function getMemberDisplayPhone(profile: MemberProfileResponse | null): string {
  return profile?.profile?.phone?.trim() || 'N/A';
}

export default function DepositsPage() {
  const t = useTranslations('dashboard');
  const locale = useLocale();
  // WO-27 — SWR, not an effect. See lib/use-api.ts.
  const {
    data: pageData,
    error: loadError,
    isLoading,
    refresh,
  } = useApiAll<[{ deposits: Deposit[]; currentBalance: number }, MemberProfileResponse]>([
    '/v1/dashboard/member/deposits',
    '/v1/dashboard/member/profile',
  ]);
  useRedirectOnUnauthorized(loadError);

  const deposits = useMemo<Deposit[]>(() => pageData?.[0]?.deposits ?? [], [pageData]);
  const memberProfile = useMemo<MemberProfileResponse | null>(() => pageData?.[1] ?? null, [pageData]);
  const currentBalance = useMemo(
    () => pageData?.[1]?.accountSummary?.currentBalance ?? pageData?.[0]?.currentBalance ?? 0,
    [pageData],
  );

  // Courtesy notice period in days (ADR-030), via fetchSettings (token required).
  const { data: settings } = useSWR<Record<string, string> | null>(
    '/api/v1/settings',
    () => fetchSettings(),
    { revalidateOnFocus: false, shouldRetryOnError: false },
  );
  const noticePeriodDays = useMemo(() => {
    const parsed = Number(settings?.['loan.noticePeriodDays']);
    return Number.isFinite(parsed) && parsed > 0 ? Math.trunc(parsed) : 0;
  }, [settings]);

  // Submitting a request fails for its own reasons; kept apart from the read.
  const [actionError, setActionError] = useState<string | null>(null);
  const [actionSuccess, setActionSuccess] = useState<string | null>(null);
  const [isRequestSubmitting, setIsRequestSubmitting] = useState(false);
  const [showDepositForm, setShowDepositForm] = useState(false);
  const [requestAmount, setRequestAmount] = useState('');
  const [requestReference, setRequestReference] = useState('');
  const [requestNotes, setRequestNotes] = useState('');

  const resetDepositForm = () => {
    setRequestAmount('');
    setRequestReference('');
    setRequestNotes('');
  };

  const closeDepositForm = () => {
    setShowDepositForm(false);
    resetDepositForm();
  };


  const totalDeposited = useMemo(
    () => deposits
      .filter((d) => d.status === 'PROCESSED' || d.status === 'CONFIRMED')
      .reduce((sum, d) => sum + d.amount, 0),
    [deposits],
  );

  const pendingRequests = useMemo(
    () => deposits.filter((d) => d.status === 'PENDING').length,
    [deposits],
  );

  const formatDate = (dateStr: string) => {
    return new Date(dateStr).toLocaleDateString(locale === 'bn' ? 'bn-BD' : 'en-BD', {
      year: 'numeric',
      month: 'short',
      day: 'numeric',
    });
  };

  const getStatusBadge = (status: DepositStatus) => {
    const styles: Record<DepositStatus, string> = {
      PENDING: 'bg-amber-100 text-amber-700',
      PROCESSED: 'bg-blue-100 text-blue-700',
      CONFIRMED: 'bg-green-100 text-green-700',
      DISPUTED: 'bg-orange-100 text-orange-700',
      REJECTED: 'bg-red-100 text-red-700',
    };
    const labels: Record<DepositStatus, { bn: string; en: string }> = {
      PENDING: { bn: 'অপেক্ষমাণ', en: 'Pending' },
      PROCESSED: { bn: 'প্রক্রিয়াধীন', en: 'Processed' },
      CONFIRMED: { bn: 'নিশ্চিত', en: 'Confirmed' },
      DISPUTED: { bn: 'বিতর্কিত', en: 'Disputed' },
      REJECTED: { bn: 'প্রত্যাখ্যাত', en: 'Rejected' },
    };
    return (
      <span className={`inline-flex items-center px-2 py-0.5 text-xs font-medium ${styles[status]}`}>
        {locale === 'bn' ? labels[status].bn : labels[status].en}
      </span>
    );
  };

  const [downloadingPdfKey, setDownloadingPdfKey] = useState<string | null>(null);
  const downloadingPdfRef = useRef<string | null>(null);

  const handleDownloadStatement = async () => {
    if (!memberProfile || deposits.length === 0) return;
    const key = 'statement';
    if (downloadingPdfRef.current === key) return;
    downloadingPdfRef.current = key;
    setDownloadingPdfKey(key);
    try {
      const { buildStatement, downloadDocumentPDF, fetchOrgSettings } =
        await import('@/lib/documents');
      const orgSettings = await fetchOrgSettings();
      const now = new Date();
      const oneYearAgo = new Date(now.getFullYear() - 1, now.getMonth(), now.getDate());
      const statementDoc = buildStatement({
        memberName: getMemberDisplayName(memberProfile),
        accountNo: getAccountNoForDisplay(memberProfile),
        memberPhone: getMemberDisplayPhone(memberProfile),
        periodStart: oneYearAgo.toISOString(),
        periodEnd: now.toISOString(),
        openingBalance: 0,
        closingBalance: currentBalance,
        totalDeposits: totalDeposited,
        totalWithdrawals: 0,
        transactions: deposits.map(d => ({
          date: d.date,
          type: 'DEPOSIT',
          amount: d.amount,
          balance: (d.balanceAfter || 0),
          description: d.notes || 'Deposit',
          receiptNumber: d.id,
        })),
      }, orgSettings);
      await downloadDocumentPDF(statementDoc);
    } catch (error) {
      console.error('Failed to download statement:', error);
    } finally {
      downloadingPdfRef.current = null;
      setDownloadingPdfKey((current) => (current === key ? null : current));
    }
  };

  const handlePrintReceipt = async (deposit: Deposit) => {
    if (!memberProfile) return;
    const key = `receipt:${deposit.id}`;
    if (downloadingPdfRef.current === key) return;
    downloadingPdfRef.current = key;
    setDownloadingPdfKey(key);
    try {
      const { buildReceipt, downloadDocumentPDF, fetchOrgSettings } =
        await import('@/lib/documents');
      const orgSettings = await fetchOrgSettings();
      const receiptDoc = buildReceipt({
        receiptNumber: deposit.id,
        type: 'DEPOSIT',
        amount: deposit.amount,
        date: deposit.date,
        memberName: getMemberDisplayName(memberProfile),
        accountNo: getAccountNoForDisplay(memberProfile),
        memberPhone: getMemberDisplayPhone(memberProfile),
        balanceAfter: (deposit.balanceAfter || 0),
        processedBy: deposit.processedBy,
        notes: deposit.notes,
      }, orgSettings);
      await downloadDocumentPDF(receiptDoc);
    } catch (error) {
      console.error('Failed to download receipt:', error);
    } finally {
      downloadingPdfRef.current = null;
      setDownloadingPdfKey((current) => (current === key ? null : current));
    }
  };

  const handleSubmitDepositRequest = async () => {
    setActionError(null);
    setActionSuccess(null);

    // Whole taka, or refuse it (rule 1). It used to parseFloat and round, so a
    // member requesting 500.75 was confirmed for 501.
    const amountValue = parseWholeTaka(requestAmount);
    if (amountValue === null) {
      setActionError(
        locale === 'bn'
          ? 'পূর্ণ টাকায় পরিমাণ দিন (পয়সা নয়)'
          : 'Enter a whole-taka amount, with no paisa',
      );
      return;
    }
    if (!requestReference.trim()) {
      setActionError(locale === 'bn' ? 'bKash রেফারেন্স দিন' : 'Enter your bKash reference');
      return;
    }

    try {
      setIsRequestSubmitting(true);
      await apiPost('/v1/dashboard/member/requests/deposit', {
        amount: amountValue,
        bkashReference: requestReference.trim(),
        notes: requestNotes.trim(),
      });
      resetDepositForm();
      setShowDepositForm(false);
      setActionSuccess(
        locale === 'bn'
          ? 'ডিপোজিট অনুরোধ জমা হয়েছে। অনুমোদনের পর ব্যালেন্সে যুক্ত হবে।'
          : 'Deposit request submitted. It will be added after approval.',
      );
      await refresh();
    } catch (e: any) {
      setActionError(e?.message ?? (locale === 'bn' ? 'অনুরোধ জমা দেওয়া যায়নি' : 'Failed to submit request'));
    } finally {
      setIsRequestSubmitting(false);
    }
  };

  return (
    <div className="space-y-4">
      {actionError && (
        <div className="border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-800">
          {actionError}
        </div>
      )}
      {actionSuccess && (
        <div className="border border-emerald-200 bg-emerald-50 px-4 py-3 text-sm text-emerald-800">
          {actionSuccess}
        </div>
      )}

      {/* Header */}
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-lg font-semibold text-gray-900">{t('myDeposits')}</h1>
          <p className="text-sm text-gray-500">
            {locale === 'bn' ? 'আপনার আমানতের ইতিহাস' : 'Your deposit history'}
          </p>
        </div>
        {deposits.length > 0 && (
          <Button
            size="sm"
            variant="outline"
            onClick={() => void handleDownloadStatement()}
            disabled={downloadingPdfKey === 'statement'}
            className="h-8 gap-1"
          >
            {downloadingPdfKey === 'statement' ? (
              <Loader2 className="h-4 w-4 animate-spin" />
            ) : (
              <Download className="h-4 w-4" />
            )}
            {locale === 'bn' ? 'বিবরণী' : 'Statement'}
          </Button>
        )}
      </div>

      {/* Deposit Request */}
      <div className="border border-gray-200 bg-white">
        {!showDepositForm ? (
          <div className="flex flex-col gap-3 p-4 sm:flex-row sm:items-center sm:justify-between">
            <div>
              <h2 className="text-sm font-semibold text-gray-900">
                {locale === 'bn' ? 'নতুন ডিপোজিট' : 'New Deposit'}
              </h2>
              <p className="text-xs text-gray-500 mt-1">
                {pendingRequests > 0
                  ? locale === 'bn'
                    ? `${pendingRequests} টি অনুরোধ অপেক্ষমাণ`
                    : `${pendingRequests} request(s) pending`
                  : locale === 'bn'
                    ? 'bKash-এ টাকা পাঠানোর পর অনুরোধ জমা দিন।'
                    : 'Submit a request after sending money via bKash.'}
              </p>
            </div>
            <Button onClick={() => setShowDepositForm(true)} className="gap-2 shrink-0">
              <PlusCircle className="h-4 w-4" />
              {locale === 'bn' ? 'ডিপোজিট যোগ করুন' : 'Add Deposit'}
            </Button>
          </div>
        ) : (
          <>
            <div className="px-4 py-3 border-b border-gray-200 bg-gray-50 flex items-start justify-between gap-3">
              <div>
                <h2 className="text-sm font-semibold">
                  {locale === 'bn' ? 'নতুন ডিপোজিট অনুরোধ' : 'New Deposit Request'}
                </h2>
                <p className="text-xs text-gray-500 mt-1">
                  {locale === 'bn'
                    ? 'bKash-এ টাকা পাঠানোর পর এখানে পরিমাণ ও রেফারেন্স দিন।'
                    : 'After sending money via bKash, submit amount and reference here.'}
                </p>
              </div>
              <button
                type="button"
                onClick={closeDepositForm}
                className="text-gray-400 hover:text-gray-600 p-1"
                aria-label={locale === 'bn' ? 'বন্ধ করুন' : 'Close'}
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            <div className="p-4 grid gap-4 md:grid-cols-3">
              <div className="space-y-2">
                <Label>{locale === 'bn' ? 'পরিমাণ (টাকা)' : 'Amount (BDT)'}</Label>
                <Input
                  type="number"
                  min="1"
                  step="1"
                  inputMode="numeric"
                  placeholder="0"
                  value={requestAmount}
                  onChange={(e) => setRequestAmount(e.target.value)}
                />
              </div>
              <div className="space-y-2">
                <Label>{locale === 'bn' ? 'bKash রেফারেন্স' : 'bKash Reference'}</Label>
                <Input
                  placeholder={locale === 'bn' ? 'লেনদেন রেফারেন্স নম্বর' : 'Transaction reference number'}
                  value={requestReference}
                  onChange={(e) => setRequestReference(e.target.value)}
                />
              </div>
              <div className="space-y-2 md:col-span-3">
                <Label>{locale === 'bn' ? 'নোট (ঐচ্ছিক)' : 'Notes (optional)'}</Label>
                <Textarea
                  placeholder={locale === 'bn' ? 'অতিরিক্ত তথ্য...' : 'Additional details...'}
                  value={requestNotes}
                  onChange={(e) => setRequestNotes(e.target.value)}
                />
              </div>
              <div className="md:col-span-3 flex flex-wrap items-center justify-end gap-2">
                <Button variant="outline" onClick={closeDepositForm} disabled={isRequestSubmitting}>
                  {locale === 'bn' ? 'বাতিল' : 'Cancel'}
                </Button>
                <Button onClick={handleSubmitDepositRequest} disabled={isRequestSubmitting} className="gap-2">
                  <PlusCircle className="h-4 w-4" />
                  {isRequestSubmitting
                    ? (locale === 'bn' ? 'জমা হচ্ছে...' : 'Submitting...')
                    : (locale === 'bn' ? 'অনুরোধ পাঠান' : 'Submit Request')}
                </Button>
              </div>
            </div>
          </>
        )}
      </div>

      {/* How to withdraw: the notice the foundation asks for, not a rule (ADR-030). */}
      {noticePeriodDays > 0 && (
        <div className="border border-gray-200 bg-white">
          <div className="flex items-start gap-3 p-4">
            <CalendarClock className="h-4 w-4 mt-0.5 shrink-0 text-gray-400" />
            <div>
              <h2 className="text-sm font-semibold text-gray-900">
                {locale === 'bn' ? 'টাকা তুলতে চাইলে' : 'Withdrawing your savings'}
              </h2>
              <p className="text-xs text-gray-500 mt-1">
                {locale === 'bn'
                  ? `আপনার মাঠকর্মীকে জানান। উত্তোলনের অন্তত ${noticePeriodDays} দিন আগে জানাতে অনুরোধ করা হয়, যাতে টাকা প্রস্তুত রাখা যায়।`
                  : `Tell your field worker. We ask for at least ${noticePeriodDays} days' notice so the money can be ready for you.`}
              </p>
            </div>
          </div>
        </div>
      )}

      {/* Summary Stats */}
      <div className="border border-gray-200 bg-white">
        <div className="grid grid-cols-2 divide-x divide-gray-100">
          <div className="p-4">
            <div className="flex items-center gap-2 text-sm text-gray-500 mb-1">
              <Wallet className="h-4 w-4" />
              {t('totalDeposited')}
            </div>
            <p className="text-xl font-bold text-green-600">{formatCurrency(totalDeposited, locale)}</p>
          </div>
          <div className="p-4">
            <div className="flex items-center gap-2 text-sm text-gray-500 mb-1">
              <ArrowUpRight className="h-4 w-4 text-emerald-500" />
              {t('currentBalance')}
            </div>
            <p className="text-xl font-bold text-emerald-600">{formatCurrency(currentBalance, locale)}</p>
          </div>
        </div>
      </div>

      {/* Deposits Table */}
      <div className="border border-gray-200 bg-white">
        <div className="px-4 py-3 border-b border-gray-200 bg-gray-50">
          <h2 className="text-sm font-semibold">{t('depositHistory')}</h2>
        </div>
        {isLoading ? (
          <div className="text-center py-8 text-gray-500 text-sm">
            {locale === 'bn' ? 'লোড হচ্ছে...' : 'Loading...'}
          </div>
        ) : deposits.length === 0 ? (
          <div className="text-center py-8 text-gray-500 text-sm">
            {locale === 'bn' ? 'কোন আমানত পাওয়া যায়নি' : 'No deposits found'}
          </div>
        ) : (
          <table className="w-full text-sm">
            <thead className="border-b border-gray-200 bg-gray-50/50">
              <tr>
                <th className="text-left py-2 px-4 font-medium text-gray-600">
                  {locale === 'bn' ? 'তারিখ' : 'Date'}
                </th>
                <th className="text-left py-2 px-4 font-medium text-gray-600">
                  {locale === 'bn' ? 'রেফারেন্স/রসিদ' : 'Reference/Receipt'}
                </th>
                <th className="text-left py-2 px-4 font-medium text-gray-600">
                  {locale === 'bn' ? 'স্ট্যাটাস' : 'Status'}
                </th>
                <th className="text-right py-2 px-4 font-medium text-gray-600">
                  {locale === 'bn' ? 'পরিমাণ' : 'Amount'}
                </th>
                <th className="text-right py-2 px-4 font-medium text-gray-600">
                  {locale === 'bn' ? 'ব্যালেন্স' : 'Balance'}
                </th>
                <th className="py-2 px-4"></th>
              </tr>
            </thead>
            <tbody>
              {deposits.map((deposit) => {
                const canPrint = deposit.status === 'PROCESSED' || deposit.status === 'CONFIRMED';
                return (
                  <tr key={deposit.id} className="border-b border-gray-100 last:border-0 hover:bg-gray-50">
                    <td className="py-3 px-4 text-gray-600">{formatDate(deposit.date)}</td>
                    <td className="py-3 px-4 text-gray-600">{deposit.id || '-'}</td>
                    <td className="py-3 px-4">{getStatusBadge(deposit.status)}</td>
                    <td className="py-3 px-4 text-right font-medium text-green-600">
                      +{formatCurrency(deposit.amount, locale)}
                    </td>
                    <td className="py-3 px-4 text-right text-gray-600">
                      {deposit.balanceAfter !== undefined ? formatCurrency(deposit.balanceAfter, locale) : '-'}
                    </td>
                    <td className="py-3 px-4 text-right">
                      {canPrint ? (
                        <button
                          onClick={() => void handlePrintReceipt(deposit)}
                          disabled={downloadingPdfKey === `receipt:${deposit.id}`}
                          className="text-gray-400 hover:text-gray-600 disabled:opacity-50"
                          title={locale === 'bn' ? 'রসিদ পিডিএফ ডাউনলোড' : 'Download PDF receipt'}
                          aria-label={locale === 'bn' ? 'রসিদ পিডিএফ ডাউনলোড' : 'Download PDF receipt'}
                        >
                          {downloadingPdfKey === `receipt:${deposit.id}` ? (
                            <Loader2 className="h-4 w-4 animate-spin" />
                          ) : (
                            <Download className="h-4 w-4" />
                          )}
                        </button>
                      ) : (
                        <span className="text-xs text-gray-400">-</span>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
    </div>
  );
}
