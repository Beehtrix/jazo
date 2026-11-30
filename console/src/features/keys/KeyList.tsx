// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useRef, useState } from "react";

import { useApi } from "@/api/hooks";
import { useAuth } from "@/auth/AuthProvider";
import { DataTable, type Column } from "@/components/DataTable";
import { cliHint, EquivalentCommand } from "@/components/EquivalentCommand";
import { ErrorBanner } from "@/components/ErrorBanner";
import { Truncate } from "@/components/Truncate";
import { WriteResult } from "@/components/WriteResult";
import { NO_ALLOWED_MODELS } from "@/features/tenants/format";
import { TenantPicker, useTenantChoice } from "@/features/tenants/TenantPicker";
import { formatDateTime } from "@/lib/format";
import { can } from "@/lib/roles";
import { usePolling } from "@/lib/usePolling";
import { useReturnFocus } from "@/lib/useReturnFocus";

import { CreateKeyDialog } from "./CreateKeyDialog";
import { isFinalKeyPhase, keyPhaseText, platformKeyText, type Key, type KeyListAnswer } from "./format";
import { RevokeKeyDialog } from "./RevokeKeyDialog";

// MAX_KEY_SHOWN: a key name is a DNS label (63 characters at most); a longer
// one, set outside the API, is cut.
const MAX_KEY_SHOWN = 64;

// KeyList is the screen « Clés API »: the keys of the tenant chosen among
// those of the caller (name, phase, date; never a value), their creation and
// revocation for a tenant administrator and the platform administrator. A
// list holding a key being issued or revoked is read again every 5 s.
export function KeyList() {
  const { me } = useAuth();
  const choice = useTenantChoice();
  const t = choice.selected;
  const tenant = t?.name ?? null;
  const keys = useApi<KeyListAnswer>(tenant === null ? null : `/api/v1/tenants/${encodeURIComponent(tenant)}/keys`);
  const list = keys.data?.keys ?? [];
  // After a passing failure (5xx) the last list stays and is read again, the
  // delay doubled; a 4xx drops it, and the reading stops.
  usePolling(list.some((k) => !isFinalKeyPhase(k.phase)), keys);
  const writer = me && tenant !== null ? can(me, "keyWrite", tenant) : false;

  const [creating, setCreating] = useState(false);
  const [revoking, setRevoking] = useState<string | null>(null);
  const [done, setDone] = useState<{ message: string; cli?: string } | null>(null);
  // The write right gone (another tenant, fewer rights), the dialogs forget
  // their target: they close, and do not open again by themselves if the
  // right comes back. (State adjusted during render, as React recommends for
  // a change of a prop.)
  const [wasWriter, setWasWriter] = useState(writer);
  if (wasWriter !== writer) {
    setWasWriter(writer);
    if (!writer) {
      setCreating(false);
      setRevoking(null);
    }
  }
  // The button that opened a dialog gets the focus back when it closes, the
  // heading when that button is gone (the row of a revoked key).
  const { fallbackRef, remember, restore } = useReturnFocus<HTMLHeadingElement>();
  const createButton = useRef<HTMLButtonElement>(null);

  const columns: Column<Key>[] = [
    { key: "name", header: "Nom", cell: (k) => <span className="font-mono"><Truncate text={k.name} max={MAX_KEY_SHOWN} /></span> },
    { key: "phase", header: "Phase", cell: (k) => <Truncate text={keyPhaseText(k.phase)} max={40} /> },
    { key: "created", header: "Créée le", cell: (k) => <Truncate text={formatDateTime(k.createdAt)} max={40} /> },
    {
      key: "action",
      header: "Action",
      cell: (k) => {
        const platform = tenant === null ? null : platformKeyText(tenant, k.name);
        return platform !== null ? (
          <span className="text-slate-600">{platform}</span>
        ) : writer ? (
          <button
            type="button"
            aria-label={`Révoquer ${k.name}`}
            onClick={(e) => {
              remember(e.currentTarget);
              setDone(null);
              setRevoking(k.name);
            }}
            className="rounded border border-red-300 bg-white px-2 py-1 text-red-800 hover:bg-red-50"
          >
            Révoquer
          </button>
        ) : null;
      },
    },
  ];

  const closeCreate = () => {
    setCreating(false);
    restore();
  };
  const closeRevoke = () => {
    setRevoking(null);
    restore();
  };

  return (
    <>
      <div className="flex items-center justify-between gap-4">
        <h1 ref={fallbackRef} tabIndex={-1} className="text-2xl font-semibold focus:outline-none">
          Clés API
        </h1>
        {writer ? (
          <button
            ref={createButton}
            type="button"
            onClick={() => {
              remember(createButton.current);
              setDone(null);
              setCreating(true);
            }}
            className="rounded bg-blue-700 px-3 py-1 text-white hover:bg-blue-800"
          >
            Créer une clé
          </button>
        ) : null}
      </div>
      <TenantPicker choice={choice} />
      {t && t.allowedModels.length === 0 ? <p className="mt-2 text-sm text-amber-900">{NO_ALLOWED_MODELS}</p> : null}
      {done ? <WriteResult message={done.message} cli={done.cli} /> : null}
      {keys.error ? <ErrorBanner error={keys.error} onRetry={keys.reload} /> : null}
      <div className="mt-4">
        {keys.data ? (
          <DataTable caption="Clés API" columns={columns} rows={list} rowKey={(k) => k.name} empty="Aucune clé pour ce locataire." />
        ) : keys.loading ? (
          <p className="text-sm text-slate-700">Lecture…</p>
        ) : null}
      </div>
      {tenant !== null ? <EquivalentCommand cli={cliHint("keys", { tenant })} /> : null}

      {/* Always mounted, closed when the rights drop: a <dialog> is never
          removed while open. */}
      <CreateKeyDialog
        key="create-dialog"
        tenant={tenant ?? ""}
        open={writer && tenant !== null && creating}
        onClose={closeCreate}
        onIssued={(r) => {
          setDone({
            message: `Clé « ${r.name} » créée pour « ${tenant} ».`,
            cli: r.equivalent.cli,
          });
          keys.reload();
        }}
        onNotIssued={() => keys.reload()}
      />
      <RevokeKeyDialog
        key="revoke-dialog"
        tenant={tenant ?? ""}
        name={revoking}
        open={writer && tenant !== null && revoking !== null}
        onClose={closeRevoke}
        onRevoked={(r) => {
          setDone({
            message: `Clé « ${r.name} » révoquée.`,
            cli: r.equivalent.cli,
          });
          closeRevoke();
          keys.reload();
        }}
      />
    </>
  );
}
