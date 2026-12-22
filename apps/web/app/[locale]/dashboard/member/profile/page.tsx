'use client';

import { useMemo, useRef, useState } from 'react';
import type { MaritalStatus } from '@prisma/client';
import { useTranslations, useLocale } from 'next-intl';
import {
  User,
  Phone,
  MapPin,
  UserCheck,
  Shield,
  Users,
  FileText,
  Download,
  AlertCircle,
  Lock,
  Loader2,
} from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { Button } from '@/components/ui/button';
import { AvatarUpload } from '@/components/ui/avatar-upload';
import {
  MEMBER_PROFILE_PATH,
  MemberProfileEditForm,
  type MemberProfileAddress,
} from '@/components/dashboard/member-profile-edit-form';
import { apiGet } from '@/lib/api';
import { useApi, useRedirectOnUnauthorized } from '@/lib/use-api';
import { formatCurrency } from '@/lib/utils';
import { PasswordChangeDialog } from '@/components/ui/password-change-dialog';

interface UserProfile {
  accountNo: string;
  nameEn: string;
  nameBn: string;
  fatherName: string;
  motherName: string;
  phone: string;
  email?: string;
  nidNumber: string;
  dateOfBirth: string;
  maritalStatus: MaritalStatus;
  gender: 'MALE' | 'FEMALE';
  permanentAddress: MemberProfileAddress;
  presentAddress: MemberProfileAddress;
  memberSince: string;
  status: 'ACTIVE' | 'PENDING' | 'SUSPENDED';
  avatarUrl?: string;
}

interface Nominee {
  name: string;
  relationship: string;
  nidNumber: string;
  phone?: string;
}

interface MemberTransaction {
  /** The receipt number — the id IS it (ADR-044). */
  id: string;
  type: string;
  amount: number;
  date: string;
  balanceAfter: number;
  description?: string;
}

// Module scope, so they are stable identities.
const emptyAddress: UserProfile['permanentAddress'] = {
  houseNo: '',
  roadNo: '',
  village: '',
  union: '',
  policeStation: '',
  district: '',
};

const addressKinds = ['permanentAddress', 'presentAddress'] as const;

export default function ProfilePage() {
  const t = useTranslations('dashboard');
  const editT = useTranslations('dashboard.profileEdit');
  const locale = useLocale();
  const [showPasswordModal, setShowPasswordModal] = useState(false);
  const [editing, setEditing] = useState<'name' | 'maritalStatus' | 'email' | (typeof addressKinds)[number] | null>(null);

  // WO-27 — SWR, not an effect. See lib/use-api.ts.
  const {
    data: profileData,
    error: loadError,
    isLoading,
    refresh,
  } = useApi<{
    profile?: UserProfile;
    nominee?: Nominee;
    accountSummary?: {
      currentBalance?: number;
      hasActiveLoan?: boolean;
      isGuarantor?: boolean;
    };
  }>(MEMBER_PROFILE_PATH);
  useRedirectOnUnauthorized(loadError);

  const profile = useMemo<UserProfile>(() => {
    const p = profileData?.profile;
    return {
      accountNo: p?.accountNo ?? '',
      nameEn: p?.nameEn ?? '',
      nameBn: p?.nameBn ?? '',
      fatherName: p?.fatherName ?? '',
      motherName: p?.motherName ?? '',
      phone: p?.phone ?? '',
      email: p?.email,
      nidNumber: p?.nidNumber ?? '',
      dateOfBirth: p?.dateOfBirth ?? '',
      maritalStatus: p?.maritalStatus ?? 'UNMARRIED',
      gender: p?.gender === 'FEMALE' ? 'FEMALE' : 'MALE',
      permanentAddress: { ...emptyAddress, ...p?.permanentAddress },
      presentAddress: { ...emptyAddress, ...p?.presentAddress },
      memberSince: p?.memberSince ?? '',
      status: p?.status === 'ACTIVE' ? 'ACTIVE' : p?.status === 'SUSPENDED' ? 'SUSPENDED' : 'PENDING',
      avatarUrl: p?.avatarUrl ?? undefined,
    };
  }, [profileData]);

  const displayName = locale === 'bn' ? profile.nameBn || profile.nameEn : profile.nameEn || profile.nameBn;
  const canEdit = profile.status === 'ACTIVE';
  const hasCurrentEmail = Boolean(profile.email?.includes('@'));
  const closeEditor = () => setEditing(null);
  const refreshEdits = () => {
    if (editing === 'name') window.dispatchEvent(new Event('auth-change'));
    void refresh();
    closeEditor();
  };

  // Read-only until FR-06 (T-18) gives the nominee an endpoint that writes it.
  const nominee = useMemo<Nominee>(() => {
    const n = profileData?.nominee;
    return {
      name: n?.name ?? '',
      relationship: n?.relationship ?? '',
      nidNumber: n?.nidNumber ?? '',
      phone: n?.phone,
    };
  }, [profileData]);

  const accountSummary = useMemo(
    () => ({
      currentBalance: profileData?.accountSummary?.currentBalance ?? 0,
      hasActiveLoan: profileData?.accountSummary?.hasActiveLoan ?? false,
      isGuarantor: profileData?.accountSummary?.isGuarantor ?? false,
    }),
    [profileData],
  );

  const [downloadingDocument, setDownloadingDocument] = useState<'statement' | 'certificate' | null>(null);
  const downloadingDocRef = useRef<'statement' | 'certificate' | null>(null);
  // Downloading a document fails for its own reasons; kept apart from the read.
  const [documentError, setDocumentError] = useState<string | null>(null);
  const actionError = documentError ?? loadError;



  const formatDate = (dateStr: string) => {
    if (!dateStr) return '-';
    const date = new Date(dateStr);
    if (Number.isNaN(date.getTime())) return '-';
    return date.toLocaleDateString(locale === 'bn' ? 'bn-BD' : 'en-BD', {
      year: 'numeric',
      month: 'long',
      day: 'numeric',
    });
  };

  const formatAddress = (addr: UserProfile['permanentAddress']) => {
    return [addr.houseNo, addr.roadNo, addr.village, addr.union, addr.policeStation, addr.district]
      .map((part) => part.trim())
      .filter(Boolean)
      .join(', ');
  };

  const handleDownloadStatement = async () => {
    if (downloadingDocRef.current !== null) return;
    downloadingDocRef.current = 'statement';
    setDownloadingDocument('statement');
    setDocumentError(null);
    try {
      const { buildStatement, downloadDocumentPDF, fetchOrgSettings } =
        await import('@/lib/documents');
      const orgSettings = await fetchOrgSettings();
      const transactions = await apiGet<MemberTransaction[]>('/v1/dashboard/member/transactions');
      const statementTransactions = (transactions ?? [])
        .filter((tx) => tx.type === 'DEPOSIT' || tx.type === 'WITHDRAWAL')
        .sort((a, b) => new Date(a.date).getTime() - new Date(b.date).getTime());

      const first = statementTransactions[0];
      const openingBalanceBdt = first
        ? (first.type === 'DEPOSIT' ? first.balanceAfter - first.amount : first.balanceAfter + first.amount)
        : accountSummary.currentBalance;

      const totalDepositsBdt = statementTransactions
        .filter((tx) => tx.type === 'DEPOSIT')
        .reduce((sum, tx) => sum + tx.amount, 0);

      const totalWithdrawalsBdt = statementTransactions
        .filter((tx) => tx.type === 'WITHDRAWAL')
        .reduce((sum, tx) => sum + tx.amount, 0);

      const now = new Date().toISOString();
      const statementDoc = buildStatement(
        {
          memberName: profile.nameEn || profile.nameBn,
          accountNo: profile.accountNo || 'N/A',
          memberPhone: profile.phone || 'N/A',
          periodStart: statementTransactions[0]?.date || now,
          periodEnd: statementTransactions[statementTransactions.length - 1]?.date || now,
          openingBalance: Math.round(openingBalanceBdt ),
          closingBalance: Math.round(accountSummary.currentBalance ),
          totalDeposits: Math.round(totalDepositsBdt ),
          totalWithdrawals: Math.round(totalWithdrawalsBdt ),
          transactions: statementTransactions.map((tx) => ({
            date: tx.date,
            type: tx.type,
            amount: Math.round(tx.amount ),
            balance: Math.round(tx.balanceAfter ),
            description: tx.description,
            receiptNumber: tx.id,
          })),
        },
        orgSettings
      );

      await downloadDocumentPDF(statementDoc);
    } catch (e: any) {
      setDocumentError(e?.message ?? 'Failed to generate statement');
    } finally {
      downloadingDocRef.current = null;
      setDownloadingDocument(null);
    }
  };

  const handleDownloadCertificate = async () => {
    if (downloadingDocRef.current !== null) return;
    downloadingDocRef.current = 'certificate';
    setDownloadingDocument('certificate');
    setDocumentError(null);
    try {
      const { buildMembershipCertificate, downloadDocumentPDF, fetchOrgSettings } =
        await import('@/lib/documents');
      const orgSettings = await fetchOrgSettings();
      const certificateDoc = buildMembershipCertificate(
        {
          memberName: profile.nameEn || profile.nameBn,
          accountNo: profile.accountNo || 'N/A',
          memberSince: profile.memberSince || new Date().toISOString(),
          phone: profile.phone || undefined,
          address: formatAddress(profile.permanentAddress),
        },
        orgSettings
      );
      await downloadDocumentPDF(certificateDoc);
    } catch (e: any) {
      setDocumentError(e?.message ?? 'Failed to generate certificate');
    } finally {
      downloadingDocRef.current = null;
      setDownloadingDocument(null);
    }
  };

  if (isLoading) {
    return (
      <div className="flex min-h-[300px] items-center justify-center">
        <p className="text-muted-foreground">{locale === 'bn' ? 'লোড হচ্ছে...' : 'Loading...'}</p>
      </div>
    );
  }

  return (
    <div className="space-y-6 max-w-4xl mx-auto">
      {actionError && (
        <div className="rounded-lg border border-red-200 bg-red-50 p-4 text-sm text-red-800">
          {actionError}
        </div>
      )}

      {/* Profile Header */}
      <Card className="rounded-2xl border-slate-200 shadow-xs overflow-hidden">
        <div className="bg-linear-to-r from-emerald-600 to-teal-600 px-6 py-8">
          <div className="flex flex-col sm:flex-row items-center gap-6">
            <div className="h-24 w-24 rounded-full bg-white/20 flex items-center justify-center text-white text-4xl font-bold border-4 border-white/30">
              <AvatarUpload
                currentAvatarUrl={profile.avatarUrl}
                userName={displayName}
                size="lg"
                editable
                // The upload has already written the new URL server-side, so
                // re-reading is both simpler and guaranteed to agree with it.
                onUploadComplete={() => {
                  void refresh();
                }}
              />
            </div>
            <div className="min-w-0 text-center sm:text-left text-white flex-1">
              <h2 className="text-2xl font-bold break-words">{displayName}</h2>
              <p className="opacity-90">{profile.accountNo}</p>
              <div className="mt-2 flex flex-wrap gap-2 justify-center sm:justify-start">
                <span className={`inline-flex items-center gap-1 px-3 py-1 rounded-full text-sm ${
                  profile.status === 'ACTIVE' ? 'bg-green-500' : 'bg-amber-500'
                }`}>
                  <UserCheck className="h-3 w-3" />
                  {profile.status === 'ACTIVE'
                    ? locale === 'bn' ? 'সক্রিয়' : 'Active'
                    : locale === 'bn' ? 'অপেক্ষমান' : 'Pending'}
                </span>
              </div>
            </div>
            <div className="text-center sm:text-right text-white">
              <Button variant="secondary" size="sm" className="mb-3" onClick={() => setShowPasswordModal(true)}>
                <Lock className="h-4 w-4 mr-2" />
                {locale === 'bn' ? 'পাসওয়ার্ড পরিবর্তন' : 'Change Password'}
              </Button>
              <p className="text-sm opacity-80">{t('memberSince')}</p>
              <p className="font-semibold">{formatDate(profile.memberSince)}</p>
            </div>
          </div>
        </div>
      </Card>

      {/* Personal Information */}
      <Card className="rounded-2xl border-slate-200 shadow-xs">
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <User className="h-5 w-5 text-emerald-600" />
            {t('personalInfo')}
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-6">
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="space-y-1">
              <p className="text-sm text-muted-foreground">{t('fullName')}</p>
              <p className="font-medium break-words">{displayName}</p>
              {canEdit && editing !== 'name' && (
                <Button variant="outline" size="sm" onClick={() => setEditing('name')} disabled={editing !== null}>
                  {editT('editName')}
                </Button>
              )}
            </div>
            <div className="space-y-1">
              <p className="text-sm text-muted-foreground">{t('fatherName')}</p>
              <p className="font-medium">{profile.fatherName}</p>
            </div>
            <div className="space-y-1">
              <p className="text-sm text-muted-foreground">{t('motherName')}</p>
              <p className="font-medium">{profile.motherName}</p>
            </div>
            <div className="space-y-1">
              <p className="text-sm text-muted-foreground">{t('dateOfBirth')}</p>
              <p className="font-medium">{formatDate(profile.dateOfBirth)}</p>
            </div>
            <div className="space-y-1">
              <p className="text-sm text-muted-foreground">{t('maritalStatus')}</p>
              <p className="font-medium">{t(`maritalStatuses.${profile.maritalStatus}`)}</p>
              {canEdit && editing !== 'maritalStatus' && (
                <Button variant="outline" size="sm" onClick={() => setEditing('maritalStatus')} disabled={editing !== null}>
                  {editT('editMaritalStatus')}
                </Button>
              )}
            </div>
            <div className="space-y-1">
              <p className="text-sm text-muted-foreground">{t('nidNumber')}</p>
              <p className="font-medium">{profile.nidNumber}</p>
            </div>
          </div>
          {editing === 'name' && (
            <MemberProfileEditForm
              edit={{ kind: 'name', nameEn: profile.nameEn, nameBn: profile.nameBn }}
              onCancel={closeEditor}
              onSaved={refreshEdits}
            />
          )}
          {editing === 'maritalStatus' && (
            <MemberProfileEditForm
              edit={{ kind: 'maritalStatus', value: profile.maritalStatus }}
              onCancel={closeEditor}
              onSaved={refreshEdits}
            />
          )}

          <div className="pt-4 border-t">
            <h4 className="text-sm font-semibold mb-3 flex items-center gap-2">
              <Phone className="h-4 w-4 text-muted-foreground" />
              {locale === 'bn' ? 'যোগাযোগ তথ্য' : 'Contact Information'}
            </h4>
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="space-y-1">
                <p className="text-sm text-muted-foreground">{t('phone')}</p>
                <p className="font-medium">{profile.phone}</p>
              </div>
              <div className="min-w-0 space-y-1">
                <p className="text-sm text-muted-foreground">{t('email')}</p>
                <p className="font-medium break-words">{hasCurrentEmail ? profile.email : editT('noEmail')}</p>
                {canEdit && editing !== 'email' && (
                  <Button variant="outline" size="sm" onClick={() => setEditing('email')} disabled={editing !== null}>
                    {editT(hasCurrentEmail ? 'editEmail' : 'addEmail')}
                  </Button>
                )}
              </div>
            </div>
            {editing === 'email' && (
              <div className="mt-4">
                <MemberProfileEditForm
                  edit={{ kind: 'email', hasCurrentEmail }}
                  onCancel={closeEditor}
                  onSaved={refreshEdits}
                />
              </div>
            )}
          </div>

          <div className="pt-4 border-t">
            <h4 className="text-sm font-semibold mb-3 flex items-center gap-2">
              <MapPin className="h-4 w-4 text-muted-foreground" />
              {t('address')}
            </h4>
            <div className="grid gap-4 sm:grid-cols-2">
              {addressKinds.map((kind) => (
                <div key={kind} className="min-w-0 space-y-1">
                  <p className="text-sm text-muted-foreground">{t(kind)}</p>
                  <p className="font-medium break-words">{formatAddress(profile[kind]) || editT('noAddress')}</p>
                  {canEdit && editing !== kind && (
                    <Button variant="outline" size="sm" aria-label={editT(kind)} onClick={() => setEditing(kind)} disabled={editing !== null}>
                      {editT('editAddress')}
                    </Button>
                  )}
                </div>
              ))}
            </div>
            {(editing === 'permanentAddress' || editing === 'presentAddress') && (
              <div className="mt-4">
                <MemberProfileEditForm
                  edit={{ kind: editing, address: profile[editing] }}
                  onCancel={closeEditor}
                  onSaved={refreshEdits}
                />
              </div>
            )}
          </div>
        </CardContent>
      </Card>

      {/* Nominee Information */}
      <Card className="rounded-2xl border-slate-200 shadow-xs">
        <CardHeader>
          <div className="flex items-center justify-between">
            <CardTitle className="flex items-center gap-2">
              <Users className="h-5 w-5 text-emerald-600" />
              {t('nomineeInfo')}
            </CardTitle>
          </div>
        </CardHeader>
        <CardContent>
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="space-y-1">
              <p className="text-sm text-muted-foreground">{t('nomineeName')}</p>
              <p className="font-medium">{nominee.name}</p>
            </div>
            <div className="space-y-1">
              <p className="text-sm text-muted-foreground">{t('nomineeRelation')}</p>
              <p className="font-medium">{nominee.relationship}</p>
            </div>
            <div className="space-y-1">
              <p className="text-sm text-muted-foreground">{t('nomineeNid')}</p>
              <p className="font-medium">{nominee.nidNumber}</p>
            </div>
            {nominee.phone && (
              <div className="space-y-1">
                <p className="text-sm text-muted-foreground">{t('phone')}</p>
                <p className="font-medium">{nominee.phone}</p>
              </div>
            )}
          </div>
        </CardContent>
      </Card>

      {/* Account Summary */}
      <Card className="rounded-2xl border-slate-200 shadow-xs">
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Shield className="h-5 w-5 text-emerald-600" />
            {locale === 'bn' ? 'একাউন্ট সারাংশ' : 'Account Summary'}
          </CardTitle>
        </CardHeader>
        <CardContent>
          <div className="space-y-4">
            <div className="flex flex-col sm:flex-row gap-4 items-start sm:items-center justify-between">
              <div>
                <p className="text-sm text-muted-foreground">{t('currentBalance')}</p>
                <p className="text-2xl font-bold text-primary">{formatCurrency(accountSummary.currentBalance, locale)}</p>
              </div>
            </div>
            
            {/* Status indicators */}
            <div className="grid gap-3 sm:grid-cols-2">
              <div className={`flex items-center gap-2 p-3 rounded-lg ${accountSummary.hasActiveLoan ? 'bg-amber-50 text-amber-800' : 'bg-green-50 text-green-800'}`}>
                <AlertCircle className="h-4 w-4" />
                <span className="text-sm">
                  {accountSummary.hasActiveLoan
                    ? (locale === 'bn' ? 'সক্রিয় ঋণ আছে' : 'Has Active Loan')
                    : (locale === 'bn' ? 'কোন সক্রিয় ঋণ নেই' : 'No Active Loan')}
                </span>
              </div>
              <div className={`flex items-center gap-2 p-3 rounded-lg ${accountSummary.isGuarantor ? 'bg-amber-50 text-amber-800' : 'bg-green-50 text-green-800'}`}>
                <Users className="h-4 w-4" />
                <span className="text-sm">
                  {accountSummary.isGuarantor
                    ? (locale === 'bn' ? 'জামিনদার হিসেবে আছেন' : 'Serving as Guarantor')
                    : (locale === 'bn' ? 'জামিনদার নন' : 'Not a Guarantor')}
                </span>
              </div>
            </div>

            {/* Info Notice */}
            <div className="flex items-start gap-3 rounded-lg bg-blue-50 p-4 text-blue-800">
              <AlertCircle className="h-5 w-5 shrink-0 mt-0.5" />
              <div>
                <p className="text-sm">
                  {locale === 'bn'
                    ? 'আমানত জমা বা উত্তোলন করতে চাইলে অফিসে যোগাযোগ করুন অথবা কাস্টমার সাপোর্টে মেসেজ করুন।'
                    : 'To make a deposit or withdrawal, please visit the office or contact customer support.'}
                </p>
              </div>
            </div>
          </div>
        </CardContent>
      </Card>

      {/* Documents */}
      <Card className="rounded-2xl border-slate-200 shadow-xs">
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <FileText className="h-5 w-5 text-emerald-600" />
            {locale === 'bn' ? 'ডকুমেন্ট' : 'Documents'}
          </CardTitle>
        </CardHeader>
        <CardContent>
          <div className="flex flex-wrap gap-3">
            <Button
              variant="outline"
              className="gap-2"
              onClick={() => void handleDownloadStatement()}
              disabled={downloadingDocument !== null}
            >
              {downloadingDocument === 'statement' ? (
                <Loader2 className="h-4 w-4 animate-spin" />
              ) : (
                <Download className="h-4 w-4" />
              )}
              {t('downloadStatement')}
            </Button>
            <Button
              variant="outline"
              className="gap-2"
              onClick={() => void handleDownloadCertificate()}
              disabled={downloadingDocument !== null}
            >
              {downloadingDocument === 'certificate' ? (
                <Loader2 className="h-4 w-4 animate-spin" />
              ) : (
                <Download className="h-4 w-4" />
              )}
              {locale === 'bn' ? 'সদস্যপদ সার্টিফিকেট' : 'Membership Certificate'}
            </Button>
          </div>
        </CardContent>
      </Card>

      <PasswordChangeDialog
        locale={locale}
        open={showPasswordModal}
        onOpenChange={setShowPasswordModal}
      />
    </div>
  );
}
