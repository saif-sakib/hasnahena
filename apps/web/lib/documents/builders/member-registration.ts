/**
 * Member registration record — complete application and profile details with
 * submitted identity documents. English only (ADR-012).
 */

import { buildDocumentId, documentFilename, formatDate, orDash } from '../format';
import { DEFAULT_ORG, getOrgNameEn } from '../theme';
import type {
  Block,
  DocumentImageItem,
  DocumentModel,
  Field,
  MemberRegistrationData,
  OrgSettings,
  RegistrationAddressData,
  RegistrationDocumentItem,
} from '../types';

const STATUS_LABELS: Record<string, string> = {
  ACTIVE: 'Active',
  PENDING: 'Pending Approval',
  SUSPENDED: 'Suspended',
  INACTIVE: 'Inactive',
};

const GENDER_LABELS: Record<string, string> = {
  MALE: 'Male',
  FEMALE: 'Female',
  OTHER: 'Other',
};

const MARITAL_LABELS: Record<string, string> = {
  UNMARRIED: 'Unmarried',
  MARRIED: 'Married',
};

const DOC_TYPE_LABELS: Record<string, string> = {
  member_photo: 'Member Photo',
  passport_photo: 'Passport Photo',
  nid_front: 'NID Front',
  nid_back: 'NID Back',
  member_signature: 'Member Signature',
  nominee_photo: 'Nominee Photo',
};

const DOC_ORDER = [
  'member_photo',
  'passport_photo',
  'nid_front',
  'nid_back',
  'member_signature',
  'nominee_photo',
];

function enumLabel(value: string | undefined, labels: Record<string, string>): string {
  const clean = value?.trim();
  if (!clean) return '—';
  const mapped = labels[clean.toUpperCase()];
  if (mapped) return mapped;
  return clean
    .toLowerCase()
    .replace(/_/g, ' ')
    .replace(/\b\w/g, (ch) => ch.toUpperCase());
}

function docLabel(doc: RegistrationDocumentItem, index: number): string {
  const key = doc.type?.trim().toLowerCase();
  if (key && DOC_TYPE_LABELS[key]) return DOC_TYPE_LABELS[key];
  if (key) {
    return key.replace(/_/g, ' ').replace(/\b\w/g, (ch) => ch.toUpperCase());
  }
  return `Document ${index + 1}`;
}

function sortDocuments(documents: RegistrationDocumentItem[]): RegistrationDocumentItem[] {
  return [...documents].sort((a, b) => {
    const idxA = DOC_ORDER.indexOf(a.type?.trim().toLowerCase());
    const idxB = DOC_ORDER.indexOf(b.type?.trim().toLowerCase());
    const rankA = idxA === -1 ? DOC_ORDER.length : idxA;
    const rankB = idxB === -1 ? DOC_ORDER.length : idxB;
    return rankA - rankB;
  });
}

function addressFields(address?: RegistrationAddressData): Field[] {
  return [
    { label: 'House no', value: orDash(address?.houseNo) },
    { label: 'Road no', value: orDash(address?.roadNo) },
    { label: 'Village', value: orDash(address?.village) },
    { label: 'Union', value: orDash(address?.union) },
    { label: 'Police station', value: orDash(address?.policeStation) },
    { label: 'District', value: orDash(address?.district) },
  ];
}

function hasAnyAddressValue(address?: RegistrationAddressData): boolean {
  if (!address) return false;
  return [
    address.houseNo,
    address.roadNo,
    address.village,
    address.union,
    address.policeStation,
    address.district,
  ].some((value) => Boolean(value?.trim()));
}

function addressesMatch(
  permanent?: RegistrationAddressData,
  present?: RegistrationAddressData,
): boolean {
  if (!hasAnyAddressValue(permanent) || !hasAnyAddressValue(present)) return false;
  const norm = (value?: string) => (value ?? '').trim();
  return (
    norm(permanent?.houseNo) === norm(present?.houseNo)
    && norm(permanent?.roadNo) === norm(present?.roadNo)
    && norm(permanent?.village) === norm(present?.village)
    && norm(permanent?.union) === norm(present?.union)
    && norm(permanent?.policeStation) === norm(present?.policeStation)
    && norm(permanent?.district) === norm(present?.district)
  );
}

export function buildMemberRegistration(
  data: MemberRegistrationData,
  org: OrgSettings = DEFAULT_ORG,
): DocumentModel {
  const accountNo = data.accountNo?.trim();
  const formNumber = data.formNumber?.trim();
  const primaryRef = accountNo || formNumber || 'NA';
  const refLabel = accountNo ? 'Account No' : 'Application No';
  const refValue = accountNo ? accountNo : orDash(formNumber);

  const summaryFields: Field[] = [];
  if (accountNo) {
    summaryFields.push({ label: 'Account No', value: accountNo });
  }
  if (formNumber) {
    summaryFields.push({ label: 'Application No', value: formNumber });
  }
  summaryFields.push(
    { label: 'Status', value: enumLabel(data.status, STATUS_LABELS) },
    { label: 'Registered on', value: formatDate(data.registeredAt) },
  );
  if (data.approvedAt) {
    summaryFields.push({ label: 'Approved on', value: formatDate(data.approvedAt) });
  }
  if (data.approvedByName?.trim()) {
    summaryFields.push({ label: 'Approved by', value: data.approvedByName.trim() });
  }
  if (data.branchName?.trim()) {
    const branchLabel = data.branchCode?.trim()
      ? `${data.branchName.trim()} (${data.branchCode.trim()})`
      : data.branchName.trim();
    summaryFields.push({ label: 'Assigned office', value: branchLabel });
  }

  const personalFields: Field[] = [
    { label: 'Full name', value: orDash(data.nameEn) },
    { label: "Father's name", value: orDash(data.fatherName) },
    { label: "Mother's name", value: orDash(data.motherName) },
    { label: 'Mobile', value: orDash(data.phone) },
    { label: 'Email', value: orDash(data.email) },
    { label: 'NID number', value: orDash(data.nidNumber) },
    { label: 'Date of birth', value: formatDate(data.dateOfBirth) },
    { label: 'Gender', value: enumLabel(data.gender, GENDER_LABELS) },
    { label: 'Blood group', value: orDash(data.bloodGroup) },
    { label: 'Profession', value: orDash(data.profession) },
    { label: 'Marital status', value: enumLabel(data.maritalStatus, MARITAL_LABELS) },
    {
      label: 'Number of children',
      value: String(Number.isFinite(data.childrenCount) ? data.childrenCount : 0),
    },
  ];

  const presentFields: Field[] = addressesMatch(data.permanentAddress, data.presentAddress)
    ? [{ label: 'Address', value: 'Same as permanent address', wide: true }]
    : addressFields(data.presentAddress);

  const nomineeFields: Field[] = [
    { label: 'Nominee name', value: orDash(data.nominee?.name) },
    { label: 'Relationship', value: orDash(data.nominee?.relationship) },
    { label: 'Nominee NID', value: orDash(data.nominee?.nidNumber) },
    { label: 'Nominee mobile', value: orDash(data.nominee?.phone) },
  ];

  const imageItems: DocumentImageItem[] = sortDocuments(
    (data.documents ?? []).filter((doc) => Boolean(doc.url?.trim())),
  ).map((doc, index) => ({
    label: docLabel(doc, index),
    src: doc.url.trim(),
    caption: doc.uploadedAt ? `Uploaded ${formatDate(doc.uploadedAt)}` : undefined,
  }));

  const blocks: Block[] = [
    { kind: 'fields', title: 'Registration Summary', fields: summaryFields },
    { kind: 'fields', title: 'Personal Information', fields: personalFields },
    { kind: 'fields', title: 'Permanent Address', fields: addressFields(data.permanentAddress) },
    { kind: 'fields', title: 'Present Address', fields: presentFields },
    { kind: 'fields', title: 'Nominee Information', fields: nomineeFields },
    {
      kind: 'images',
      title: 'Submitted Documents',
      items: imageItems,
      emptyText: 'No registration documents on file.',
    },
    {
      kind: 'notice',
      text:
        'This registration record reflects the foundation’s member file at the time of generation. ' +
        'Official physical registers and signed documents remain the final record.',
    },
    {
      kind: 'signatures',
      signatures: [
        { role: 'Member signature', who: orDash(data.nameEn) },
        { role: 'Verified by', who: getOrgNameEn(org) },
      ],
    },
  ];

  return {
    title: 'Member Registration Record',
    refLabel,
    refValue,
    documentId: buildDocumentId('REG', primaryRef),
    filename: documentFilename('Member-Registration', accountNo || formNumber || data.nameEn),
    org,
    blocks,
  };
}
