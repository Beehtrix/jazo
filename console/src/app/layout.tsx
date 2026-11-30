// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { Metadata } from "next";
import type { ReactNode } from "react";

import { AuthProvider } from "@/auth/AuthProvider";
import { Shell } from "@/components/Shell";

import "./globals.css";

export const metadata: Metadata = {
  title: "Console JAZO",
  robots: { index: false, follow: false },
};

export default function RootLayout({ children }: { children: ReactNode }) {
  return (
    <html lang="fr">
      <body className="min-h-screen bg-slate-50 font-sans text-slate-900 antialiased">
        <AuthProvider>
          <Shell>{children}</Shell>
        </AuthProvider>
      </body>
    </html>
  );
}
