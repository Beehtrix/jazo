// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useState } from "react";

import { useAuth } from "@/auth/AuthProvider";
import { cliHint, EquivalentCommand } from "@/components/EquivalentCommand";
import { can } from "@/lib/roles";

import { PlatformOverview } from "./PlatformOverview";
import { TeamOverview } from "./TeamOverview";

// Overview is the screen « Vue d'ensemble »: the platform's figures for its
// administrator, one card per tenant for a team role.
export function Overview() {
  const { me } = useAuth();
  const [round, setRound] = useState(0);
  if (!me) {
    return null;
  }
  const platform = can(me, "platformMetrics");
  return (
    <>
      <div className="flex items-center justify-between gap-4">
        <h1 className="text-2xl font-semibold">Vue d&apos;ensemble</h1>
        <button type="button" onClick={() => setRound((r) => r + 1)} className="rounded border border-slate-300 bg-white px-3 py-1 text-sm hover:bg-slate-50">
          Actualiser
        </button>
      </div>
      {platform ? <PlatformOverview round={round} /> : <TeamOverview tenants={me.tenants.map((t) => t.name)} round={round} />}
      <EquivalentCommand cli={cliHint(platform ? "overview" : "tenants")} />
    </>
  );
}
