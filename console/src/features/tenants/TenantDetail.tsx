// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import Link from "next/link";
import { useEffect, useRef, useState, type ReactNode } from "react";

import type { paths } from "@/api/schema";
import { useApi } from "@/api/hooks";
import { useAuth } from "@/auth/AuthProvider";
import { cliHint, EquivalentCommand } from "@/components/EquivalentCommand";
import { ErrorBanner } from "@/components/ErrorBanner";
import { Truncate } from "@/components/Truncate";
import { WriteResult } from "@/components/WriteResult";
import { formatInteger } from "@/lib/format";
import { can } from "@/lib/roles";
import { usePolling } from "@/lib/usePolling";

import { DeleteTenantDialog, type TenantDeleted } from "./DeleteTenantDialog";
import { TenantForm } from "./TenantForm";
import { gpuQuotaText, NO_ALLOWED_MODELS, readyText, tokenQuotaText } from "./format";
import { validateTenantName } from "./validation";

type TenantAnswer = paths["/api/v1/tenants/{tenant}"]["get"]["responses"]["200"]["content"]["application/json"];

// The tenants the platform needs (the installer's administration key, the
// chat interface): the API refuses their deletion (409), the console offers
// none.
export const PROTECTED_TENANTS = ["default", "chat"];

const NO_PATCH_EQUIVALENT = "La CLI n'a pas de commande équivalente pour cette modification.";

function BackLink() {
  return (
    <p className="mt-6">
      <Link href="/locataires/" className="text-blue-700 underline">
        Retour aux locataires
      </Link>
    </p>
  );
}

// NotFound never names the tenant: a team administrator who types another
// team's address learns nothing of it (Review Focus 2).
function NotFound() {
  return (
    <>
      <h1 className="text-2xl font-semibold">Introuvable</h1>
      <p className="mt-4 text-slate-700">Ce locataire n&apos;existe pas, ou vous n&apos;y avez pas accès.</p>
      <BackLink />
    </>
  );
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[12rem_1fr] gap-4 border-t border-slate-200 py-2 first:border-t-0">
      <dt className="text-slate-600">{label}</dt>
      <dd className="min-w-0 break-words">{children}</dd>
    </div>
  );
}

// TenantDetail is the page of one tenant (/locataires/detail/?nom=<name>):
// its settings, their modification and its deletion for the platform
// administrator. A name that cannot be a tenant is not even asked for.
export function TenantDetail({ name }: { name: string | null }) {
  const valid = name !== null && validateTenantName(name) === null;
  const { me } = useAuth();
  const read = useApi<TenantAnswer>(valid ? `/api/v1/tenants/${encodeURIComponent(name)}` : null);
  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [patched, setPatched] = useState(false);
  const [deleted, setDeleted] = useState<TenantDeleted | null>(null);
  const t = read.data?.tenant;
  // No re-read once « Introuvable » (403, 404) or after a deletion: only a
  // reload or a navigation reads the tenant again.
  const gone = read.error?.code === "not_found" || read.error?.code === "forbidden";
  usePolling(!deleted && !gone && t !== undefined && !t.ready, read);
  // refocus: the form closed (cancel or save), « Modifier » gets the focus
  // back; after a deletion, the heading of the result gets it.
  const [refocus, setRefocus] = useState(0);
  const editButton = useRef<HTMLButtonElement>(null);
  const resultHeading = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    if (refocus > 0) {
      editButton.current?.focus();
    }
  }, [refocus]);
  useEffect(() => {
    if (deleted) {
      resultHeading.current?.focus();
    }
  }, [deleted]);

  if (!valid || read.error?.code === "not_found" || read.error?.code === "forbidden") {
    return <NotFound />;
  }
  const writer = me && name !== null ? can(me, "tenantWrite", name) : false;
  // The dialog stays mounted (closed) once the deletion is done: a modal
  // <dialog> is closed, never removed while open. frame puts it at one place
  // (second child, a stable key) in both states of the page, so that React
  // keeps the same instance, which closes itself.
  const dialog =
    writer && valid && (t || deleted) ? (
      <DeleteTenantDialog
        key="delete-dialog"
        name={name}
        open={deleting}
        onClose={() => setDeleting(false)}
        onDeleted={(r) => {
          setDeleting(false);
          setDeleted(r);
        }}
      />
    ) : null;
  const frame = (page: ReactNode) => (
    <>
      {page}
      {dialog}
    </>
  );

  if (deleted) {
    return frame(
      <>
        <h1 ref={resultHeading} tabIndex={-1} className="font-mono text-2xl font-semibold focus:outline-none">
          {deleted.name}
        </h1>
        <WriteResult message={`Suppression du locataire « ${deleted.name} » demandée.`} cli={deleted.equivalent.cli} />
        <p className="mt-2 text-sm text-slate-700">L&apos;opérateur retire ensuite son espace de noms, ses clés et ses modèles.</p>
        <BackLink />
      </>,
    );
  }

  const closeForm = () => {
    setEditing(false);
    setRefocus((n) => n + 1);
  };
  const onPatched = () => {
    closeForm();
    setPatched(true);
    read.reload();
  };

  return frame(
    <>
      <p className="text-sm">
        <Link href="/locataires/" className="text-blue-700 underline">
          Locataires
        </Link>
      </p>
      <div className="mt-1 flex items-center justify-between gap-4">
        <h1 className="font-mono text-2xl font-semibold">{name}</h1>
        {writer && t && !editing ? (
          <div className="flex gap-2">
            <button
              ref={editButton}
              type="button"
              onClick={() => {
                setPatched(false);
                setEditing(true);
              }}
              className="rounded border border-slate-300 bg-white px-3 py-1 hover:bg-slate-50"
            >
              Modifier
            </button>
            {!PROTECTED_TENANTS.includes(name) ? (
              <button type="button" onClick={() => setDeleting(true)} className="rounded bg-red-700 px-3 py-1 text-white hover:bg-red-800">
                Supprimer
              </button>
            ) : null}
          </div>
        ) : null}
      </div>
      {read.error ? <ErrorBanner error={read.error} onRetry={read.reload} /> : null}
      {patched ? <WriteResult message={`Locataire « ${name} » modifié.`} cli={undefined} noEquivalent={NO_PATCH_EQUIVALENT} /> : null}
      {writer && t && editing ? <TenantForm key={t.name} mode="edit" tenant={t} onDone={onPatched} onCancel={closeForm} /> : null}
      {t ? (
        <dl className="mt-4 rounded border border-slate-200 bg-white px-4 py-2 text-sm">
          <Row label="Nom affiché">{t.displayName ? <Truncate text={t.displayName} max={200} /> : "—"}</Row>
          <Row label="État">{readyText(t)}</Row>
          <Row label="Jetons du mois">
            <span>{formatInteger(t.usage.tokens)}</span>
            {t.quotaExceeded ? <span className="ml-2 font-medium text-red-800">quota dépassé</span> : null}
          </Row>
          <Row label="Quota de jetons par mois">{tokenQuotaText(t.tokenQuotaPerMonth)}</Row>
          <Row label="Quota de GPU">{gpuQuotaText(t.gpuQuota)}</Row>
          <Row label="Modèles autorisés">
            {t.allowedModels.length === 0 ? (
              <span className="text-amber-900">{NO_ALLOWED_MODELS}</span>
            ) : (
              <ul className="font-mono">
                {t.allowedModels.map((m) => (
                  <li key={m}>
                    <Truncate text={m} max={127} />
                  </li>
                ))}
              </ul>
            )}
          </Row>
        </dl>
      ) : read.loading ? (
        <p className="mt-4 text-sm text-slate-700">Lecture…</p>
      ) : null}
      <EquivalentCommand cli={cliHint("tenants")} />
    </>,
  );
}
