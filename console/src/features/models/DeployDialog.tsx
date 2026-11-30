// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useEffect, useRef, useState, type FormEvent } from "react";

import { apiFetch } from "@/api/client";
import { ErrorBanner } from "@/components/ErrorBanner";
import { Field } from "@/components/Field";
import { Modal } from "@/components/Modal";
import { Truncate } from "@/components/Truncate";
import { useSubmit } from "@/lib/useSubmit";

import { takesGpu, type CatalogEntry, type ModelCreate, type ModelWrite } from "./format";
import { checkDeploy, defaultInstanceName, type DeployErrors, type DeployValues } from "./validation";

type Props = {
  open: boolean;
  entry: CatalogEntry | null;
  // tenants: those a dedicated instance can be deployed in.
  tenants: string[];
  onClose: () => void;
  onDeployed: (r: ModelWrite) => void;
};

const inputClass = "mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1 aria-[invalid=true]:border-red-600";
const fieldOrder: (keyof DeployValues)[] = ["name", "target", "gpuFraction", "gpuCount", "minReplicas", "maxReplicas"];

function body(entry: CatalogEntry, v: DeployValues): ModelCreate {
  const b: ModelCreate = {
    model: entry.name,
    minReplicas: Number(v.minReplicas.trim()),
    maxReplicas: Number(v.maxReplicas.trim()),
  };
  // An empty name is not sent: the API takes its default one.
  if (v.name.trim() !== "") {
    b.name = v.name.trim();
  }
  if (takesGpu(entry.runtime)) {
    if (v.gpuFraction.trim() !== "") {
      b.gpuFraction = v.gpuFraction.trim();
    }
    if (v.gpuCount.trim() !== "") {
      b.gpuCount = Number(v.gpuCount.trim());
    }
  }
  return b;
}

// DeployForm is the content of the dialog: a fresh one at each opening.
function DeployForm({ entry, tenants, onClose, onDeployed, onPending }: Omit<Props, "open" | "entry"> & { entry: CatalogEntry; onPending: (p: boolean) => void }) {
  const [values, setValues] = useState<DeployValues>({
    name: defaultInstanceName(entry.name),
    target: "",
    gpuFraction: "",
    gpuCount: "",
    minReplicas: "1",
    maxReplicas: "1",
  });
  const [errors, setErrors] = useState<DeployErrors>({});
  const [focusRound, setFocusRound] = useState(0);
  const submit = useSubmit();
  const form = useRef<HTMLFormElement>(null);
  const gpu = takesGpu(entry.runtime);

  useEffect(() => {
    form.current?.querySelector<HTMLInputElement>("input")?.focus();
  }, []);
  useEffect(() => {
    if (focusRound > 0) {
      form.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus();
    }
  }, [focusRound]);

  const field = (k: keyof DeployValues) => ({
    value: values[k],
    onChange: (e: { target: { value: string } }) => setValues((v) => ({ ...v, [k]: e.target.value })),
  });

  const onSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (submit.pending) {
      return;
    }
    const found = checkDeploy(values, { gpu });
    setErrors(Object.fromEntries(fieldOrder.filter((k) => found[k]).map((k) => [k, found[k]])));
    if (Object.keys(found).length > 0) {
      submit.clearError();
      setFocusRound((n) => n + 1);
      return;
    }
    const b = body(entry, values);
    const path = values.target === "" ? "/api/v1/models" : `/api/v1/tenants/${encodeURIComponent(values.target)}/models`;
    const r = await submit.run(async () => {
      // The dialog learns of the request in the same render as the button
      // (no effect in between): an Escape right after the click is refused.
      onPending(true);
      try {
        return await apiFetch<ModelWrite>(path, { method: "POST", body: b });
      } finally {
        onPending(false);
      }
    });
    if (r) {
      onDeployed(r);
    }
  };

  return (
    <form ref={form} onSubmit={onSubmit} noValidate>
      <Field
        label="Nom de l'instance"
        hint={`Étiquette DNS de 63 caractères au plus ; vide : le nom par défaut, « ${defaultInstanceName(entry.name)} ».`}
        error={errors.name}
      >
        {(p) => <input {...p} {...field("name")} autoComplete="off" spellCheck={false} className={inputClass} />}
      </Field>
      <Field
        label="Destination"
        hint="Un modèle partagé sert tout locataire qui l'autorise ; un modèle dédié n'est appelé que par son locataire, sous « <locataire>/<modèle> »."
        error={errors.target}
      >
        {(p) => (
          <select {...p} {...field("target")} className={inputClass}>
            <option value="">Partagé (tous les locataires autorisés)</option>
            {tenants.map((t) => (
              <option key={t} value={t}>
                {`Dédié à ${t}`}
              </option>
            ))}
          </select>
        )}
      </Field>
      {gpu ? (
        <>
          <Field label="Fraction de GPU" hint="Facultatif, de la forme 0.xx (par exemple « 0.5 ») ; exclusif avec le nombre de GPU." error={errors.gpuFraction}>
            {(p) => <input {...p} {...field("gpuFraction")} inputMode="decimal" autoComplete="off" className={inputClass} />}
          </Field>
          <Field label="Nombre de GPU" hint="Facultatif, GPU entiers par réplique, de 1 à 8." error={errors.gpuCount}>
            {(p) => <input {...p} {...field("gpuCount")} inputMode="numeric" autoComplete="off" className={inputClass} />}
          </Field>
        </>
      ) : null}
      <Field label="Répliques minimales" hint="De 1 à 64." error={errors.minReplicas}>
        {(p) => <input {...p} {...field("minReplicas")} inputMode="numeric" autoComplete="off" className={inputClass} />}
      </Field>
      <Field label="Répliques maximales" hint="De 1 à 64, au moins le minimum." error={errors.maxReplicas}>
        {(p) => <input {...p} {...field("maxReplicas")} inputMode="numeric" autoComplete="off" className={inputClass} />}
      </Field>
      {submit.error ? <ErrorBanner error={submit.error} /> : null}
      <div className="mt-4 flex justify-end gap-2">
        <button type="button" onClick={onClose} disabled={submit.pending} className="rounded border border-slate-300 px-3 py-1">
          Annuler
        </button>
        <button type="submit" disabled={submit.pending} className="rounded bg-blue-700 px-3 py-1 text-white hover:bg-blue-800 disabled:opacity-50">
          Déployer
        </button>
      </div>
    </form>
  );
}

// DeployDialog deploys a catalogue entry, shared or dedicated to a tenant;
// every value is checked before the call (validation.ts), the refusal of
// the API is shown in the dialog.
export function DeployDialog({ open, entry, tenants, onClose, onDeployed }: Props) {
  const [pending, setPending] = useState(false);
  return (
    <Modal
      open={open && entry !== null}
      title={
        entry ? (
          <>
            Déployer <Truncate text={entry.name} max={80} />
          </>
        ) : (
          ""
        )
      }
      onCancel={onClose}
      blockCancel={pending}
    >
      {entry ? <DeployForm entry={entry} tenants={tenants} onClose={onClose} onDeployed={onDeployed} onPending={setPending} /> : null}
    </Modal>
  );
}
