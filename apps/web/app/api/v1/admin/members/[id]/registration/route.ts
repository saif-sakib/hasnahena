import { NextResponse } from 'next/server';
import { AddressType, UserRole } from '@prisma/client';

import { prisma } from '@/lib/prisma';
import { requireActiveAuth } from '@/lib/auth-revocation';
import { routeErrorMessage, routeErrorStatus } from '@/lib/route-errors';
import type {
  MemberRegistrationData,
  RegistrationAddressData,
} from '@/lib/documents/types';

function forbidden() {
  return NextResponse.json({ ok: false, error: 'Admins only' }, { status: 403 });
}

function isAdmin(auth: { role?: string | null }): boolean {
  return ['ADMIN', 'SUPER_ADMIN'].includes((auth.role || '').toUpperCase());
}

/**
 * Full registration record for one member (or pending applicant), including
 * addresses, nominee, and uploaded documents for the admin PDF export.
 */
export async function GET(request: Request, context: { params: Promise<{ id: string }> }) {
  try {
    const auth = await requireActiveAuth(request);
    if (!isAdmin(auth)) return forbidden();

    const { id } = await context.params;
    const memberId = id?.trim();
    if (!memberId) {
      return NextResponse.json({ ok: false, error: 'Member id is required' }, { status: 400 });
    }

    const member = await prisma.user.findFirst({
      where: { id: memberId, role: UserRole.MEMBER },
      select: {
        id: true,
        accountNo: true,
        formNumber: true,
        status: true,
        nameEn: true,
        fatherName: true,
        motherName: true,
        phone: true,
        email: true,
        nidNumber: true,
        gender: true,
        bloodGroup: true,
        profession: true,
        dateOfBirth: true,
        maritalStatus: true,
        childrenCount: true,
        createdAt: true,
        approvedAt: true,
        approvedByUser: { select: { nameEn: true } },
        assignedBranch: { select: { id: true, name: true } },
        addresses: {
          select: {
            type: true,
            houseNo: true,
            roadNo: true,
            village: true,
            union: true,
            policeStation: true,
            district: true,
          },
        },
        nominee: {
          select: {
            name: true,
            relationship: true,
            nidNumber: true,
            phone: true,
          },
        },
        documents: {
          select: {
            type: true,
            url: true,
            fileName: true,
            uploadedAt: true,
          },
          orderBy: { uploadedAt: 'asc' },
        },
      },
    });

    if (!member) {
      return NextResponse.json({ ok: false, error: 'Member not found' }, { status: 404 });
    }

    const permanent = member.addresses.find((addr) => addr.type === AddressType.PERMANENT);
    const present = member.addresses.find((addr) => addr.type === AddressType.PRESENT);
    const toAddress = (
      addr?: (typeof member.addresses)[number],
    ): RegistrationAddressData | undefined =>
      addr
        ? {
            houseNo: addr.houseNo,
            roadNo: addr.roadNo ?? undefined,
            village: addr.village,
            union: addr.union,
            policeStation: addr.policeStation,
            district: addr.district,
          }
        : undefined;

    const data: MemberRegistrationData = {
      accountNo: member.accountNo ?? undefined,
      formNumber: member.formNumber ?? undefined,
      status: member.status,
      nameEn: member.nameEn,
      fatherName: member.fatherName,
      motherName: member.motherName,
      phone: member.phone,
      email: member.email ?? undefined,
      nidNumber: member.nidNumber ?? undefined,
      gender: member.gender,
      bloodGroup: member.bloodGroup ?? undefined,
      profession: member.profession ?? undefined,
      dateOfBirth: member.dateOfBirth?.toISOString(),
      maritalStatus: member.maritalStatus,
      childrenCount: member.childrenCount,
      registeredAt: member.createdAt.toISOString(),
      approvedAt: member.approvedAt?.toISOString(),
      approvedByName: member.approvedByUser?.nameEn ?? undefined,
      branchName: member.assignedBranch?.name ?? undefined,
      branchCode: member.assignedBranch?.id ?? undefined,
      permanentAddress: toAddress(permanent),
      presentAddress: toAddress(present),
      nominee: member.nominee
        ? {
            name: member.nominee.name,
            relationship: member.nominee.relationship,
            nidNumber: member.nominee.nidNumber,
            phone: member.nominee.phone ?? undefined,
          }
        : undefined,
      documents: member.documents.map((doc) => ({
        type: doc.type,
        url: doc.url,
        fileName: doc.fileName,
        uploadedAt: doc.uploadedAt.toISOString(),
      })),
    };

    return NextResponse.json({ ok: true, data }, { status: 200 });
  } catch (error) {
    const status = routeErrorStatus(error);
    if (status) {
      return NextResponse.json(
        { ok: false, error: routeErrorMessage(error, 'Failed to load member registration') },
        { status },
      );
    }
    console.error('[Admin/Members/Registration] failed:', error);
    return NextResponse.json(
      { ok: false, error: 'Failed to load member registration' },
      { status: 500 },
    );
  }
}
