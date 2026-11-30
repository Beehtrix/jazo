// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import Link from "next/link";

// NotFound is the page of a screen the person may not open (« Journal
// d'audit » for a viewer, « Vues Grafana » outside the platform
// administrators): the same as an unknown address, nothing of the screen.
export function NotFound() {
  return (
    <>
      <h1 className="text-2xl font-semibold">Introuvable</h1>
      <p className="mt-4 text-slate-700">Cette page n&apos;existe pas, ou vous n&apos;y avez pas accès.</p>
      <p className="mt-6">
        <Link href="/" className="text-blue-700 underline">
          Retour à l&apos;accueil
        </Link>
      </p>
    </>
  );
}
