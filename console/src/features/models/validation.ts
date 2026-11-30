// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// The checks of the deploy form, made before any call: the rules of jazo-api
// (internal/api/models.go, product.BuildModelDeployment), the API remaining
// the authority. Each error is the French sentence to show.
import { validateDNSLabel } from "@/features/tenants/validation";

// The bounds of the API: replicas of an instance, whole GPUs per replica; an
// instance name is a DNS label.
const MAX_REPLICAS = 64;
const MAX_GPU_COUNT = 8;
const MAX_INSTANCE_NAME = 63;

// The schema of spec.gpu.fraction: 0.xx, strictly between 0 and 1.
const gpuFraction = /^0\.[0-9]{1,2}$/;

// DeployValues are the fields of the form, as typed; target is "" for a
// shared instance, or the tenant of a dedicated one.
export type DeployValues = {
  name: string;
  target: string;
  gpuFraction: string;
  gpuCount: string;
  minReplicas: string;
  maxReplicas: string;
};

export type DeployErrors = Partial<Record<keyof DeployValues, string>>;

// defaultInstanceName is the name the API gives an instance without one: the
// catalogue entry with its dots replaced by dashes.
export function defaultInstanceName(entry: string): string {
  return entry.replaceAll(".", "-");
}

function wholeIn(s: string, min: number, max: number): boolean {
  return /^\d+$/.test(s) && Number(s) >= min && Number(s) <= max;
}

// checkDeploy checks v; gpu tells whether the model takes GPU fields (vLLM),
// whose fields are ignored otherwise.
export function checkDeploy(v: DeployValues, { gpu }: { gpu: boolean }): DeployErrors {
  const e: DeployErrors = {};
  // Empty: the API takes defaultInstanceName of the entry.
  const name = v.name.trim() === "" ? null : validateDNSLabel(v.name.trim(), MAX_INSTANCE_NAME, "Le nom de l'instance");
  if (name) {
    e.name = name;
  }
  if (gpu) {
    const f = v.gpuFraction.trim();
    const n = v.gpuCount.trim();
    if (f !== "" && (!gpuFraction.test(f) || Number(f) === 0)) {
      e.gpuFraction = "La fraction de GPU s'écrit 0.xx : strictement entre 0 et 1, deux décimales au plus (par exemple « 0.5 »).";
    }
    if (n !== "" && !wholeIn(n, 1, MAX_GPU_COUNT)) {
      e.gpuCount = `Le nombre de GPU est un entier de 1 à ${MAX_GPU_COUNT}.`;
    } else if (f !== "" && n !== "") {
      e.gpuCount = "La fraction et le nombre de GPU sont exclusifs : n'indiquez que l'un des deux.";
    }
  }
  const min = v.minReplicas.trim();
  const max = v.maxReplicas.trim();
  if (!wholeIn(min, 1, MAX_REPLICAS)) {
    e.minReplicas = `Le nombre minimal de répliques est un entier de 1 à ${MAX_REPLICAS}.`;
  }
  if (!wholeIn(max, 1, MAX_REPLICAS)) {
    e.maxReplicas = `Le nombre maximal de répliques est un entier de 1 à ${MAX_REPLICAS}.`;
  } else if (!e.minReplicas && Number(max) < Number(min)) {
    e.maxReplicas = `Le nombre maximal de répliques doit être supérieur ou égal au minimal (${Number(min)}).`;
  }
  return e;
}
