// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";

import type { Me } from "@/api/client";
import { can } from "@/lib/roles";

type Item = { href: string; label: string; visible: (me: Me) => boolean };

// The screens of the console. Every person with a role reads the overview,
// her tenants, their models and keys; the API answers for each tenant.
export const navItems: Item[] = [
  { href: "/", label: "Vue d'ensemble", visible: () => true },
  { href: "/locataires/", label: "Locataires", visible: () => true },
  { href: "/modeles/", label: "Modèles", visible: () => true },
  { href: "/cles/", label: "Clés API", visible: () => true },
  { href: "/audit/", label: "Journal d'audit", visible: (me) => can(me, "auditRead") },
  { href: "/vues/", label: "Vues Grafana", visible: (me) => can(me, "dashboards") },
];

function isCurrent(pathname: string, href: string): boolean {
  const path = pathname.endsWith("/") ? pathname : pathname + "/";
  return href === "/" ? path === "/" : path.startsWith(href);
}

export function Nav({ me }: { me: Me }) {
  const pathname = usePathname() ?? "/";
  return (
    <nav aria-label="Navigation principale" className="w-56 shrink-0 border-r border-slate-200 bg-white">
      <p className="px-4 py-4 text-lg font-semibold">JAZO</p>
      <ul className="space-y-1 px-2">
        {navItems
          .filter((i) => i.visible(me))
          .map((i) => {
            const current = isCurrent(pathname, i.href);
            return (
              <li key={i.href}>
                <Link
                  href={i.href}
                  aria-current={current ? "page" : undefined}
                  className={`block rounded px-3 py-2 text-sm ${current ? "bg-blue-50 font-medium text-blue-800" : "text-slate-700 hover:bg-slate-100"}`}
                >
                  {i.label}
                </Link>
              </li>
            );
          })}
      </ul>
    </nav>
  );
}
