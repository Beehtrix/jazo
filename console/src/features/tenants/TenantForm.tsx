// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useEffect, useRef, useState, type FormEvent } from "react";

import { apiFetch } from "@/api/client";
import type { components } from "@/api/schema";
import { ErrorBanner } from "@/components/ErrorBanner";
import { Field } from "@/components/Field";
import { useSubmit } from "@/lib/useSubmit";

import { NO_ALLOWED_MODELS, type Tenant, type TenantWrite } from "./format";
import {
  parseAllowedModels,
  parseTokenQuota,
  validateAllowedModels,
  validateDisplayName,
  validateGpuQuota,
  validateTenantName,
  validateTokenQuota,
} from "./validation";

type TenantCreate = components["schemas"]["TenantCreate"];
type TenantPatch = components["schemas"]["TenantPatch"];

type Props =
  | { mode: "create"; onDone: (r: TenantWrite) => void; onCancel?: () => void }
  | { mode: "edit"; tenant: Tenant; onDone: (r: TenantWrite) => void; onCancel?: () => void };

type Values = { name: string; displayName: string; tokenQuota: string; gpuQuota: string; models: string };
type Errors = Partial<Record<keyof Values, string>>;

const inputClass = "mt-1 w-full max-w-md rounded border border-slate-300 bg-white px-2 py-1 aria-[invalid=true]:border-red-600";

function initial(props: Props): Values {
  if (props.mode === "create") {
    return { name: "", displayName: "", tokenQuota: "0", gpuQuota: "", models: "" };
  }
  const t = props.tenant;
  return { name: t.name, displayName: t.displayName, tokenQuota: String(t.tokenQuotaPerMonth), gpuQuota: t.gpuQuota, models: t.allowedModels.join("\n") };
}

// changes lists the fields of v that differ from the tenant t, the tenant as
// it was when the form opened: at modification only those are checked and
// sent (a value set outside the API, a display name of more than 128
// characters for instance, does not block another change; a field changed
// elsewhere meanwhile and left alone here is not sent back).
function changes(v: Values, t: Tenant): Set<keyof Values> {
  const c = new Set<keyof Values>();
  if (v.displayName !== t.displayName) {
    c.add("displayName");
  }
  if (v.tokenQuota.trim() !== String(t.tokenQuotaPerMonth)) {
    c.add("tokenQuota");
  }
  if (v.gpuQuota.trim() !== t.gpuQuota) {
    c.add("gpuQuota");
  }
  if (parseAllowedModels(v.models).join("\n") !== t.allowedModels.join("\n")) {
    c.add("models");
  }
  return c;
}

// The order of the fields on screen: the first invalid one gets the focus.
const fieldOrder: (keyof Values)[] = ["name", "displayName", "tokenQuota", "gpuQuota", "models"];

function check(v: Values, current?: Tenant): Errors {
  const e: Errors = {};
  const changed = current ? changes(v, current) : null;
  const set = (k: keyof Values, m: string | null) => {
    if (m && (changed === null || changed.has(k))) {
      e[k] = m;
    }
  };
  if (!current) {
    set("name", validateTenantName(v.name));
  }
  set("displayName", validateDisplayName(v.displayName));
  set("tokenQuota", validateTokenQuota(v.tokenQuota));
  set("gpuQuota", validateGpuQuota(v.gpuQuota));
  if (current?.gpuQuota && v.gpuQuota.trim() === "") {
    e.gpuQuota = "Le quota de GPU ne peut pas être retiré depuis la console : indiquez une quantité, ou retirez-le avec kubectl.";
  }
  // At modification the list is sent only when it changed, and then never
  // empty (an empty list would revoke every key of the tenant); at creation
  // an empty list is allowed, as by the API and the CLI (a warning says what
  // it means).
  set("models", validateAllowedModels(parseAllowedModels(v.models), { required: current !== undefined }));
  return e;
}

function createBody(v: Values): TenantCreate {
  const body: TenantCreate = { name: v.name };
  if (v.displayName !== "") {
    body.displayName = v.displayName;
  }
  body.tokenQuotaPerMonth = parseTokenQuota(v.tokenQuota);
  if (v.gpuQuota.trim() !== "") {
    body.gpuQuota = v.gpuQuota.trim();
  }
  const models = parseAllowedModels(v.models);
  if (models.length > 0) {
    body.allowedModels = models;
  }
  return body;
}

// patchBody holds the fields that differ from the tenant; empty when none.
function patchBody(v: Values, t: Tenant): TenantPatch {
  const c = changes(v, t);
  const body: TenantPatch = {};
  if (c.has("displayName")) {
    body.displayName = v.displayName;
  }
  if (c.has("tokenQuota")) {
    body.tokenQuotaPerMonth = parseTokenQuota(v.tokenQuota);
  }
  if (c.has("gpuQuota")) {
    body.gpuQuota = v.gpuQuota.trim();
  }
  if (c.has("models")) {
    body.allowedModels = parseAllowedModels(v.models);
  }
  return body;
}

// TenantForm creates a tenant, or changes one (never its name), checking
// every value before any call (validation.ts); the answer of the API goes to
// onDone, its refusal is shown as text.
export function TenantForm(props: Props) {
  const [values, setValues] = useState<Values>(() => initial(props));
  const [errors, setErrors] = useState<Errors>({});
  const [notice, setNotice] = useState("");
  const [noModelWarning, setNoModelWarning] = useState(false);
  // focusRound: a refused submit asks the first invalid field for the focus.
  const [focusRound, setFocusRound] = useState(0);
  const submit = useSubmit();
  // The tenant when the form opened (final review M5): the screen behind
  // keeps reading it, and a field changed elsewhere meanwhile must not count
  // as a change made here.
  const [current] = useState<Tenant | undefined>(() => (props.mode === "edit" ? props.tenant : undefined));
  const form = useRef<HTMLFormElement>(null);

  // Opened from a button: the keyboard goes on to its first field.
  useEffect(() => {
    form.current?.querySelector<HTMLInputElement>("input")?.focus();
  }, []);

  useEffect(() => {
    if (focusRound > 0) {
      form.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus();
    }
  }, [focusRound]);

  const field = (k: keyof Values) => ({
    value: values[k],
    onChange: (e: { target: { value: string } }) => setValues((v) => ({ ...v, [k]: e.target.value })),
  });

  const onSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (submit.pending) {
      return;
    }
    setNotice("");
    const found = check(values, current);
    setErrors(Object.fromEntries(fieldOrder.filter((k) => found[k]).map((k) => [k, found[k]])));
    if (Object.keys(found).length > 0) {
      submit.clearError();
      setFocusRound((n) => n + 1);
      return;
    }
    setNoModelWarning(props.mode === "create" && parseAllowedModels(values.models).length === 0);
    let write: () => Promise<TenantWrite>;
    if (props.mode === "create") {
      const body = createBody(values);
      write = () => apiFetch<TenantWrite>("/api/v1/tenants", { method: "POST", body });
    } else {
      const body = patchBody(values, current ?? props.tenant);
      if (Object.keys(body).length === 0) {
        setNotice("Aucune modification à enregistrer.");
        return;
      }
      write = () => apiFetch<TenantWrite>(`/api/v1/tenants/${encodeURIComponent(props.tenant.name)}`, { method: "PATCH", body });
    }
    const r = await submit.run(write);
    if (r) {
      props.onDone(r);
    }
  };

  const title = props.mode === "create" ? "Nouveau locataire" : "Modifier le locataire";
  return (
    <form ref={form} onSubmit={onSubmit} noValidate aria-label={title} className="mt-4 rounded border border-slate-200 bg-white p-4">
      <h2 className="mb-3 text-lg font-medium">{title}</h2>
      {props.mode === "create" ? (
        <Field label="Nom" hint="Étiquette DNS de 56 caractères au plus, par exemple « equipe-c ». Le nom ne change plus ensuite." error={errors.name}>
          {(p) => <input {...p} {...field("name")} autoComplete="off" spellCheck={false} className={inputClass} />}
        </Field>
      ) : null}
      <Field label="Nom affiché" hint="Facultatif, 128 caractères au plus." error={errors.displayName}>
        {(p) => <input {...p} {...field("displayName")} autoComplete="off" className={inputClass} />}
      </Field>
      <Field label="Quota de jetons par mois" hint="Nombre entier ; 0 : sans quota." error={errors.tokenQuota}>
        {(p) => <input {...p} {...field("tokenQuota")} inputMode="numeric" autoComplete="off" className={inputClass} />}
      </Field>
      <Field label="Quota de GPU" hint="Facultatif, par exemple « 1 » ou « 0.5 » ; vide : sans quota." error={errors.gpuQuota}>
        {(p) => <input {...p} {...field("gpuQuota")} inputMode="decimal" autoComplete="off" className={inputClass} />}
      </Field>
      <Field
        label="Modèles autorisés"
        hint={
          props.mode === "create"
            ? "Un nom de modèle par ligne. Sans modèle autorisé, aucune clé ne peut être émise pour l'équipe tant qu'un modèle n'est pas ajouté."
            : "Un nom de modèle par ligne ; au moins un."
        }
        error={errors.models}
        warning={noModelWarning ? NO_ALLOWED_MODELS : null}
      >
        {(p) => <textarea {...p} {...field("models")} rows={4} spellCheck={false} className={`${inputClass} font-mono text-sm`} />}
      </Field>
      {submit.error ? <ErrorBanner error={submit.error} /> : null}
      <p role="status" className="text-sm text-slate-700">
        {notice}
      </p>
      <div className="mt-3 flex gap-2">
        <button type="submit" disabled={submit.pending} className="rounded bg-blue-700 px-3 py-1 text-white hover:bg-blue-800 disabled:opacity-50">
          {props.mode === "create" ? "Créer le locataire" : "Enregistrer"}
        </button>
        {props.onCancel ? (
          <button type="button" onClick={props.onCancel} disabled={submit.pending} className="rounded border border-slate-300 px-3 py-1">
            Annuler
          </button>
        ) : null}
      </div>
    </form>
  );
}
