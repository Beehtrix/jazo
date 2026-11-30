// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { Metadata } from "next";
import Link from "next/link";

export const metadata: Metadata = { title: "Page introuvable — Console JAZO" };

export default function NotFound() {
  return (
    <>
      <h1 className="text-2xl font-semibold">Page introuvable</h1>
      <p className="mt-4 text-slate-700">Cette adresse ne correspond à aucune page de la console.</p>
      <p className="mt-6">
        <Link href="/" className="text-blue-700 underline">
          Retour à l&apos;accueil
        </Link>
      </p>
    </>
  );
}
