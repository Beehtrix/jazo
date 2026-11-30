// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useSearchParams } from "next/navigation";
import { Suspense } from "react";

import { TenantDetail } from "@/features/tenants/TenantDetail";

// The page of one tenant: /locataires/detail/?nom=<name> (a query string, the
// static export has no dynamic route, D33).
function Detail() {
  const name = useSearchParams().get("nom");
  return <TenantDetail key={name ?? ""} name={name} />;
}

export default function TenantDetailPage() {
  // useSearchParams is read in the browser only: the export renders the
  // fallback.
  return (
    <Suspense fallback={<p className="text-sm text-slate-700">Lecture…</p>}>
      <Detail />
    </Suspense>
  );
}
