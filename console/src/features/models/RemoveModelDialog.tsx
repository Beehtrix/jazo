// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { apiFetch } from "@/api/client";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { ErrorBanner } from "@/components/ErrorBanner";
import { Truncate } from "@/components/Truncate";
import { useSubmit } from "@/lib/useSubmit";

import { deletePath, type Model, type ModelDeleted } from "./format";

type Props = {
  model: Model | null;
  open: boolean;
  onClose: () => void;
  onRemoved: (r: ModelDeleted, m: Model) => void;
};

// RemoveModelDialog asks for a confirmation, then removes the instance; a
// refusal (409 for an instance the platform manages) stays shown in the
// dialog.
export function RemoveModelDialog({ model, open, onClose, onRemoved }: Props) {
  const submit = useSubmit();
  const confirm = async () => {
    if (!model) {
      return;
    }
    const r = await submit.run(() => apiFetch<ModelDeleted>(deletePath(model), { method: "DELETE" }));
    if (r) {
      onRemoved(r, model);
    }
  };
  const close = () => {
    submit.clearError();
    onClose();
  };
  return (
    <ConfirmDialog
      open={open && model !== null}
      title={
        model ? (
          <>
            Retirer le modèle « <Truncate text={model.name} max={63} /> »
          </>
        ) : (
          ""
        )
      }
      body={
        model ? (
          <>
            <p>
              L&apos;instance est supprimée et son nom d&apos;appel « <Truncate text={model.servedName} max={127} /> » est retiré des modèles
              autorisés : les applications qui l&apos;appellent recevront une erreur.
            </p>
            {submit.error ? <ErrorBanner error={submit.error} /> : null}
          </>
        ) : null
      }
      confirmLabel="Retirer"
      onConfirm={confirm}
      onClose={close}
    />
  );
}
