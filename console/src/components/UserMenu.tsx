// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import type { Me } from "@/api/client";
import { Truncate } from "@/components/Truncate";

function roleOf(me: Me): string {
  if (me.platformAdmin) {
    return "Administrateur de la plateforme";
  }
  if (me.tenants.length === 0) {
    return "Aucun rôle";
  }
  const admin = me.tenants.filter((t) => t.role === "tenant-admin").length;
  return admin > 0 ? "Administrateur d'équipe" : "Lecteur";
}

export function UserMenu({ me, onSignOut }: { me: Me; onSignOut: () => void }) {
  return (
    <div className="flex items-center gap-3 text-sm">
      <span>
        <span className="font-medium">
          <Truncate text={me.username} max={64} />
        </span>
        <span className="ml-2 text-slate-600">{roleOf(me)}</span>
      </span>
      <button type="button" onClick={onSignOut} className="rounded border border-slate-300 bg-white px-3 py-1 hover:bg-slate-50">
        Se déconnecter
      </button>
    </div>
  );
}
