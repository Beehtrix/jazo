// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useState, type ReactNode } from "react";

import { useApi } from "@/api/hooks";
import { useAuth } from "@/auth/AuthProvider";
import { cliHint, EquivalentCommand } from "@/components/EquivalentCommand";
import { ErrorBanner } from "@/components/ErrorBanner";
import { WriteResult } from "@/components/WriteResult";
import { TenantPicker, useTenantChoice } from "@/features/tenants/TenantPicker";
import { can } from "@/lib/roles";
import { usePolling } from "@/lib/usePolling";
import { useReturnFocus } from "@/lib/useReturnFocus";

import { Catalog } from "./Catalog";
import { DeployDialog } from "./DeployDialog";
import { DeployedModels } from "./DeployedModels";
import { isFinalPhase, type CatalogAnswer, type CatalogEntry, type Model, type ModelsAnswer } from "./format";
import { RemoveModelDialog } from "./RemoveModelDialog";

type Done = { message: string; cli?: string; notes: string[] };

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section aria-label={title} className="mt-6">
      <h2 className="mb-2 text-lg font-medium">{title}</h2>
      {children}
    </section>
  );
}

// moving: the list holds an instance whose phase may still change. After a
// passing failure (5xx) the last list stays and is read again, the delay
// doubled; a 4xx drops it, and the reading stops.
function moving(r: { data?: ModelsAnswer }): boolean {
  return r.data?.models.some((m) => !isFinalPhase(m.phase)) ?? false;
}

// ModelsScreen is the screen « Modèles »: the catalogue, the shared
// instances and those dedicated to the tenant chosen; the platform
// administrator deploys and removes (the API decides, its refusal is shown).
// A list holding an instance in a non-final phase is read again every 5 s.
export function ModelsScreen() {
  const { me } = useAuth();
  const writer = me ? can(me, "modelWrite") : false;
  const choice = useTenantChoice();
  const tenant = choice.selected?.name ?? null;
  const catalog = useApi<CatalogAnswer>("/api/v1/catalog");
  const shared = useApi<ModelsAnswer>("/api/v1/models");
  const dedicated = useApi<ModelsAnswer>(tenant === null ? null : `/api/v1/tenants/${encodeURIComponent(tenant)}/models`);
  usePolling(moving(shared), shared);
  usePolling(moving(dedicated), dedicated);

  const [deploying, setDeploying] = useState<CatalogEntry | null>(null);
  const [removing, setRemoving] = useState<Model | null>(null);
  const [done, setDone] = useState<Done | null>(null);
  // The write right gone, the dialogs forget their target: they close, and
  // do not open again by themselves if the right comes back. (State adjusted
  // during render, as React recommends for a change of a prop.)
  const [wasWriter, setWasWriter] = useState(writer);
  if (wasWriter !== writer) {
    setWasWriter(writer);
    if (!writer) {
      setDeploying(null);
      setRemoving(null);
    }
  }
  // The button that opened a dialog gets the focus back when it closes, the
  // heading when that button is gone (the row of a removed instance).
  const { fallbackRef, remember, restore } = useReturnFocus<HTMLHeadingElement>();

  const readAgain = () => {
    shared.reload();
    dedicated.reload();
  };
  const closeDeploy = () => {
    setDeploying(null);
    restore();
  };
  const closeRemove = () => {
    setRemoving(null);
    restore();
  };

  return (
    <>
      <h1 ref={fallbackRef} tabIndex={-1} className="text-2xl font-semibold focus:outline-none">
        Modèles
      </h1>
      {done ? (
        <>
          <WriteResult message={done.message} cli={done.cli} />
          {done.notes.map((n) => (
            <p key={n} className="mt-2 text-sm text-amber-900">
              {n}
            </p>
          ))}
        </>
      ) : null}

      <Section title="Catalogue">
        {catalog.error ? <ErrorBanner error={catalog.error} onRetry={catalog.reload} /> : null}
        {catalog.data ? (
          <Catalog
            entries={catalog.data.models}
            canDeploy={writer}
            onDeploy={(e, button) => {
              remember(button);
              setDone(null);
              setDeploying(e);
            }}
          />
        ) : catalog.loading ? (
          <p className="text-sm text-slate-700">Lecture…</p>
        ) : null}
      </Section>

      <Section title="Modèles partagés">
        {shared.error ? <ErrorBanner error={shared.error} onRetry={shared.reload} /> : null}
        {shared.data ? (
          <DeployedModels
            caption="Modèles partagés"
            models={shared.data.models}
            canRemove={writer}
            onRemove={(m, button) => {
              remember(button);
              setDone(null);
              setRemoving(m);
            }}
            empty="Aucun modèle partagé."
          />
        ) : shared.loading ? (
          <p className="text-sm text-slate-700">Lecture…</p>
        ) : null}
      </Section>

      <Section title="Modèles dédiés">
        <TenantPicker choice={choice} />
        {dedicated.error ? <ErrorBanner error={dedicated.error} onRetry={dedicated.reload} /> : null}
        {dedicated.data ? (
          <DeployedModels
            caption="Modèles dédiés"
            models={dedicated.data.models}
            canRemove={writer}
            onRemove={(m, button) => {
              remember(button);
              setDone(null);
              setRemoving(m);
            }}
            empty="Aucun modèle dédié à ce locataire."
          />
        ) : dedicated.loading ? (
          <p className="text-sm text-slate-700">Lecture…</p>
        ) : null}
      </Section>

      <EquivalentCommand cli={cliHint("models")} />

      {/* Always mounted, closed when the rights drop: a <dialog> is never
          removed while open. */}
      <DeployDialog
        key="deploy-dialog"
        open={writer && deploying !== null}
        entry={deploying}
        tenants={choice.tenants.map((t) => t.name)}
        onClose={closeDeploy}
        onDeployed={(r) => {
          setDone({ message: `Déploiement de « ${r.model.name} » demandé : le modèle démarre.`, cli: r.equivalent.cli, notes: r.warnings });
          closeDeploy();
          readAgain();
        }}
      />
      <RemoveModelDialog
        key="remove-dialog"
        open={writer && removing !== null}
        model={removing}
        onClose={closeRemove}
        onRemoved={(r) => {
          const removed = r.allowedModelsRemoved.length > 0 ? [`Retiré des modèles autorisés : ${r.allowedModelsRemoved.join(", ")}.`] : [];
          setDone({ message: `Retrait du modèle « ${r.name} » demandé.`, cli: r.equivalent.cli, notes: [...removed, ...r.warnings] });
          closeRemove();
          readAgain();
        }}
      />
    </>
  );
}
