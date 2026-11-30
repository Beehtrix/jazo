// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useAuth } from "@/auth/AuthProvider";
import { NotFound } from "@/components/NotFound";
import { DashboardFrame } from "@/features/dashboards/DashboardFrame";
import { can } from "@/lib/roles";

// The screen « Vues Grafana »: the platform administrators only, whom alone
// Grafana admits (spec §3, D38); « Introuvable » for anyone else, without a
// frame nor a link to Grafana.
export default function ViewsPage() {
  const { me, config } = useAuth();
  if (!me || !can(me, "dashboards") || !config) {
    return <NotFound />;
  }
  return (
    <>
      <h1 className="text-2xl font-semibold">Vues Grafana</h1>
      <p className="mt-1 text-sm text-slate-700">Les six vues de la plateforme, servies par Grafana, en lecture.</p>
      <DashboardFrame grafanaUrl={config.grafanaUrl} />
    </>
  );
}
