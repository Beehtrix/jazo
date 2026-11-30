// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useEffect, useRef, useState, type FormEvent } from "react";

import { apiFetch } from "@/api/client";
import { toApiError } from "@/api/errors";
import type { paths } from "@/api/schema";
import { ErrorBanner } from "@/components/ErrorBanner";
import { Field } from "@/components/Field";
import { Modal } from "@/components/Modal";
import { Truncate } from "@/components/Truncate";
import { useSubmit } from "@/lib/useSubmit";

import { KeyValueOnce } from "./KeyValueOnce";
import { validateKeyName } from "./validation";

type KeyCreated = paths["/api/v1/tenants/{tenant}/keys"]["post"]["responses"]["201"]["content"]["application/json"];

// KeyIssued is what the screen learns of a new key: never its value.
export type KeyIssued = Omit<KeyCreated, "value">;

type Props = {
  tenant: string;
  open: boolean;
  onClose: () => void;
  // onIssued: the key exists and its value is shown in the dialog.
  onIssued: (r: KeyIssued) => void;
  // onNotIssued: 504 key_not_issued, the key exists without a value.
  onNotIssued: (name: string) => void;
};

const inputClass = "mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1 aria-[invalid=true]:border-red-600";

type Shown = { name: string; value: string };

// CreateKeyBody is the content of the dialog, a fresh one at each opening:
// the form, then the value of the key issued. The value is in its state only
// and goes with it when the dialog closes (the content is unmounted).
function CreateKeyBody({ tenant, onClose, onIssued, onNotIssued, onPending }: Omit<Props, "open"> & { onPending: (p: boolean) => void }) {
  const [name, setName] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [shown, setShown] = useState<Shown | null>(null);
  const submit = useSubmit();
  const input = useRef<HTMLInputElement>(null);

  useEffect(() => {
    input.current?.focus();
  }, []);

  const onSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (submit.pending) {
      return;
    }
    const n = name.trim();
    const invalid = validateKeyName(n);
    setError(invalid);
    if (invalid) {
      submit.clearError();
      input.current?.focus();
      return;
    }
    const r = await submit.run(async () => {
      // The dialog learns of the request in the same render as the button
      // (no effect in between): an Escape right after the click is refused.
      onPending(true);
      try {
        return await apiFetch<KeyCreated>(`/api/v1/tenants/${encodeURIComponent(tenant)}/keys`, { method: "POST", body: { name: n } });
      } catch (err) {
        // The key exists without a value: the screen lists it with its phase.
        if (toApiError(err).code === "key_not_issued") {
          onNotIssued(n);
        }
        throw err;
      } finally {
        onPending(false);
      }
    });
    if (r) {
      setShown({ name: r.name, value: r.value });
      onIssued({ name: r.name, equivalent: r.equivalent });
    }
  };

  // A retry could only answer 409: the form is closed, the message says what
  // to do (revoke the key, create it again).
  const notIssued = submit.error?.code === "key_not_issued";

  if (shown) {
    return (
      <>
        <KeyValueOnce value={shown.value} />
        <div className="mt-4 flex justify-end">
          <button type="button" onClick={onClose} className="rounded bg-blue-700 px-3 py-1 text-white hover:bg-blue-800">
            Fermer
          </button>
        </div>
      </>
    );
  }
  return (
    <form onSubmit={onSubmit} noValidate>
      <Field label="Nom de la clé" hint="Étiquette DNS de 56 caractères au plus, par exemple « app-web » ; pas de terminaison « -apikey »." error={error}>
        {(p) => (
          <input
            {...p}
            ref={input}
            value={name}
            onChange={(e) => setName(e.target.value)}
            disabled={notIssued}
            autoComplete="off"
            spellCheck={false}
            className={inputClass}
          />
        )}
      </Field>
      {submit.error ? <ErrorBanner error={submit.error} /> : null}
      <div className="mt-4 flex justify-end gap-2">
        <button type="button" onClick={onClose} disabled={submit.pending} className="rounded border border-slate-300 px-3 py-1">
          {notIssued ? "Fermer" : "Annuler"}
        </button>
        {notIssued ? null : (
          <button type="submit" disabled={submit.pending} className="rounded bg-blue-700 px-3 py-1 text-white hover:bg-blue-800 disabled:opacity-50">
            Créer la clé
          </button>
        )}
      </div>
    </form>
  );
}

// CreateKeyDialog issues an API key for tenant and shows its value once.
export function CreateKeyDialog({ tenant, open, onClose, onIssued, onNotIssued }: Props) {
  const [pending, setPending] = useState(false);
  // issued: the name of the key whose value is shown (never the value).
  const [issued, setIssued] = useState<string | null>(null);
  const close = () => {
    setIssued(null);
    onClose();
  };
  const title =
    issued === null ? (
      <>
        Nouvelle clé pour « <Truncate text={tenant} max={56} /> »
      </>
    ) : (
      <>
        Clé « <Truncate text={issued} max={64} /> » créée
      </>
    );
  return (
    <Modal open={open} title={title} onCancel={close} blockCancel={pending}>
      <CreateKeyBody
        key={tenant}
        tenant={tenant}
        onClose={close}
        onIssued={(r) => {
          setIssued(r.name);
          onIssued(r);
        }}
        onNotIssued={onNotIssued}
        onPending={setPending}
      />
    </Modal>
  );
}
