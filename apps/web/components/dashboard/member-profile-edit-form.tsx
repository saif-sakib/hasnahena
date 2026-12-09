'use client';

import { useId, useRef, useState, type FormEvent } from 'react';
import type { MaritalStatus } from '@prisma/client';
import { useLocale, useTranslations } from 'next-intl';
import { useRouter } from 'next/navigation';
import Link from 'next/link';
import { Button } from '@/components/ui/button';
import { Input, type InputProps } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { toast } from '@/hooks/use-toast';
import { ApiRequestError, apiPatch, apiPost } from '@/lib/api';
import { clearClientAuthState } from '@/lib/client-auth';
import { localePath } from '@/lib/locale-path';

export const MEMBER_PROFILE_PATH = '/v1/dashboard/member/profile';

const addressFields = [
  { name: 'houseNo', limit: 50, required: true },
  { name: 'roadNo', limit: 50, required: false },
  { name: 'village', limit: 80, required: true },
  { name: 'union', limit: 80, required: true },
  { name: 'policeStation', limit: 80, required: true },
  { name: 'district', limit: 80, required: true },
] as const;

export type MemberProfileAddress = Record<(typeof addressFields)[number]['name'], string>;

type ProfileEdit =
  | { kind: 'name'; nameEn: string; nameBn: string }
  | { kind: 'maritalStatus'; value: MaritalStatus }
  | { kind: 'email'; hasCurrentEmail: boolean }
  | { kind: 'permanentAddress' | 'presentAddress'; address: MemberProfileAddress };

const formLabels = {
  name: 'editName',
  maritalStatus: 'editMaritalStatus',
  email: 'editEmail',
  permanentAddress: 'permanentAddress',
  presentAddress: 'presentAddress',
} as const;

type EmailChallenge = {
  requiresCurrentCode: boolean;
  expiresInMinutes: number;
};

const errorLabels = {
  CURRENT_PASSWORD_INCORRECT: 'incorrectPassword',
  TEMPORARY_PASSWORD: 'temporaryPassword',
  INVALID_PROFILE_UPDATE: 'invalidDetails',
  INVALID_EMAIL: 'invalidEmail',
  EMAIL_UNCHANGED: 'emailUnchanged',
  INVALID_EMAIL_CODE: 'invalidCode',
  EMAIL_UNAVAILABLE: 'emailUnavailable',
  EMAIL_CHANGE_DELIVERY_FAILED: 'deliveryFailed',
  PROFILE_RATE_LIMITED: 'rateLimited',
  RATE_LIMITED: 'rateLimited',
} as const;

function ProfileField({ label, ...props }: InputProps & { label: string }) {
  const id = useId();
  return (
    <div className="min-w-0 space-y-2">
      <Label htmlFor={id}>{label}</Label>
      <Input {...props} id={id} className="text-base sm:text-sm" />
    </div>
  );
}

const codeInputProps = {
  inputMode: 'numeric',
  pattern: '[0-9০-৯]{6}',
  maxLength: 6,
  required: true,
} as const;

function normalizeCode(value: string) {
  return value.replace(/[০-৯]/g, (digit) => String(digit.charCodeAt(0) - 0x09e6));
}

export function MemberProfileEditForm({
  edit,
  onCancel,
  onSaved,
}: {
  edit: ProfileEdit;
  onCancel: () => void;
  onSaved: () => void;
}) {
  const t = useTranslations('dashboard.profileEdit');
  const dashboardT = useTranslations('dashboard');
  const locale = useLocale();
  const router = useRouter();
  const maritalStatusId = useId();
  const submitting = useRef(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [challenge, setChallenge] = useState<EmailChallenge | null>(null);
  const [requestedEmail, setRequestedEmail] = useState('');

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (submitting.current) return;
    submitting.current = true;
    const fields = new FormData(event.currentTarget);
    const value = (name: string) => String(fields.get(name) ?? '');
    const currentPassword = value('currentPassword');
    setBusy(true);
    setError('');

    try {
      switch (edit.kind) {
        case 'name':
          await apiPatch(MEMBER_PROFILE_PATH, {
            nameEn: value('nameEn'),
            nameBn: value('nameBn'),
            currentPassword,
          });
          break;
        case 'maritalStatus':
          await apiPatch(MEMBER_PROFILE_PATH, {
            maritalStatus: value('maritalStatus'),
            currentPassword,
          });
          break;
        case 'permanentAddress':
        case 'presentAddress':
          await apiPatch(MEMBER_PROFILE_PATH, {
            [edit.kind]: Object.fromEntries(addressFields.map(({ name }) => [name, value(name)])),
            currentPassword,
          });
          break;
        case 'email':
          if (!challenge) {
            const email = value('email').trim().toLowerCase();
            const reply = await apiPost<EmailChallenge>(`${MEMBER_PROFILE_PATH}/email/request-code`, {
              email,
              currentPassword,
              locale,
            });
            setRequestedEmail(email);
            setChallenge(reply);
            return;
          }
          await apiPost(`${MEMBER_PROFILE_PATH}/email/confirm`, {
            email: requestedEmail,
            currentCode: normalizeCode(value('currentCode')),
            newCode: normalizeCode(value('newCode')),
          });
          toast({ title: t('emailChanged'), description: t('signInAgain'), variant: 'success' });
          clearClientAuthState();
          router.replace(localePath(locale, '/login'));
          return;
      }
      toast({ title: t('saved'), variant: 'success' });
      onSaved();
    } catch (cause) {
      if (cause instanceof ApiRequestError) {
        if (cause.status === 401) {
          clearClientAuthState();
          router.replace(localePath(locale, '/login'));
          return;
        }
        const label = errorLabels[cause.code as keyof typeof errorLabels];
        if (label) {
          setError(t(`error.${label}`));
          return;
        }
      }
      setError(t(edit.kind === 'email' ? 'error.emailFailed' : 'error.saveFailed'));
    } finally {
      submitting.current = false;
      setBusy(false);
    }
  }

  const submitLabel = edit.kind === 'email'
    ? challenge ? 'confirmEmail' : edit.hasCurrentEmail ? 'sendCodes' : 'sendCode'
    : 'save';

  return (
    <form
      className="rounded-lg border bg-muted/30 p-4"
      aria-label={t(formLabels[edit.kind])}
      aria-busy={busy}
      onSubmit={submit}
    >
      <fieldset disabled={busy} className="min-w-0 space-y-4">
        {edit.kind === 'name' && (
          <>
            <p className="text-sm text-muted-foreground">{t('nameHelp')}</p>
            <div className="grid gap-4 sm:grid-cols-2">
              <ProfileField
                name="nameEn" label={t('nameEn')} defaultValue={edit.nameEn}
                lang="en" maxLength={80} required autoFocus
              />
              <ProfileField
                name="nameBn" label={t('nameBn')} defaultValue={edit.nameBn}
                lang="bn" maxLength={80}
              />
            </div>
          </>
        )}
        {edit.kind === 'maritalStatus' && (
          <div className="space-y-2 sm:max-w-xs">
            <Label htmlFor={maritalStatusId}>{dashboardT('maritalStatus')}</Label>
            <select
              id={maritalStatusId}
              name="maritalStatus"
              defaultValue={edit.value}
              className="h-10 w-full rounded-sm border border-input bg-background px-3 text-base shadow-none focus-visible:border-primary focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-primary/20 sm:text-sm"
              required
              autoFocus
            >
              <option value="UNMARRIED">{dashboardT('maritalStatuses.UNMARRIED')}</option>
              <option value="MARRIED">{dashboardT('maritalStatuses.MARRIED')}</option>
            </select>
          </div>
        )}
        {(edit.kind === 'permanentAddress' || edit.kind === 'presentAddress') && (
          <div className="grid gap-4 sm:grid-cols-2">
            {addressFields.map(({ name, limit, required }, index) => (
              <ProfileField
                key={name} name={name} label={t(name)} defaultValue={edit.address[name]}
                maxLength={limit} required={required} autoFocus={index === 0}
              />
            ))}
          </div>
        )}
        {edit.kind === 'email' && (
          challenge ? (
            <div key="codes" className="space-y-4">
              <p className="text-sm text-muted-foreground break-words">
                {t(challenge.requiresCurrentCode ? 'bothCodesSent' : 'oneCodeSent', {
                  email: requestedEmail,
                  minutes: challenge.expiresInMinutes,
                })}
              </p>
              {challenge.requiresCurrentCode && (
                <ProfileField name="currentCode" label={t('currentEmailCode')} {...codeInputProps} autoFocus />
              )}
              <ProfileField
                name="newCode" label={t('newEmailCode')} {...codeInputProps}
                autoComplete={challenge.requiresCurrentCode ? 'off' : 'one-time-code'}
                autoFocus={!challenge.requiresCurrentCode}
              />
              <p className="text-sm text-muted-foreground">{t('signInAgain')}</p>
            </div>
          ) : (
            <div key="email" className="space-y-4">
              {edit.hasCurrentEmail && (
                <p className="text-sm text-muted-foreground">
                  {t('verifyBoth')}
                  {' '}
                  <Link href={localePath(locale, '/contact')} className="text-primary underline underline-offset-2">
                    {t('contactOffice')}
                  </Link>
                </p>
              )}
              <ProfileField
                name="email" label={t('newEmail')} type="email" autoComplete="email"
                spellCheck={false} maxLength={254} defaultValue={requestedEmail} required autoFocus
              />
            </div>
          )
        )}
        {!challenge && (
          <div className="sm:max-w-xs">
            <ProfileField
              type="password" name="currentPassword" label={t('currentPassword')}
              autoComplete="current-password" maxLength={72} required
            />
          </div>
        )}
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        <div className="flex flex-wrap items-center gap-2">
          <Button type="submit">{t(busy ? 'working' : submitLabel)}</Button>
          {challenge && (
            <Button
              variant="outline" type="button"
              onClick={() => {
                setChallenge(null);
                setError('');
              }}
            >
              {t('startOver')}
            </Button>
          )}
          <Button variant="ghost" type="button" onClick={onCancel}>{t('cancel')}</Button>
        </div>
      </fieldset>
    </form>
  );
}
