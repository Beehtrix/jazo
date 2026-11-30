// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { apiFetch } from "@/api/client";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { ErrorBanner } from "@/components/ErrorBanner";
import { Truncate } from "@/components/Truncate";
import { useSubmit } from "@/lib/useSubmit";

import type { KeyRevoked } from "./format";

type Props = {
  tenant: string;
  name: string | null;
  open: boolean;
  onClose: () => void;
  onRevoked: (r: KeyRevoked) => void;
};

// RevokeKeyDialog asks for a confirmation, then revokes the key; a refusal
// (409 for a key the platform manages) stays shown in the dialog.
export function RevokeKeyDialog({ tenant, name, open, onClose, onRevoked }: Props) {
  const submit = useSubmit();
  const confirm = async () => {
    if (name === null) {
      return;
    }
    const r = await submit.run(() =>
      apiFetch<KeyRevoked>(`/api/v1/tenants/${encodeURIComponent(tenant)}/keys/${encodeURIComponent(name)}`, { method: "DELETE" }),
    );
    if (r) {
      onRevoked(r);
    }
  };
  const close = () => {
    submit.clearError();
    onClose();
  };
  return (
    <ConfirmDialog
      open={open && name !== null}
      title={
        name === null ? (
          ""
        ) : (
          <>
            Révoquer la clé « <Truncate text={name} max={64} /> »
          </>
        )
      }
      body={
        <>
          <p>Les applications qui utilisent cette clé ne pourront plus appeler les modèles. Cette action est irréversible.</p>
          {submit.error ? <ErrorBanner error={submit.error} /> : null}
        </>
      }
      confirmLabel="Révoquer"
      onConfirm={confirm}
      onClose={close}
    />
  );
}
