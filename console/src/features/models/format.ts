// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// What the model screens share: the types of the API for the catalogue and
// the instances, and the words that describe them.
import type { components, paths } from "@/api/schema";
import { phaseLabel } from "@/features/overview/phases";
import { formatDecimal, formatInteger } from "@/lib/format";

export type CatalogEntry = components["schemas"]["CatalogEntry"];
export type Model = components["schemas"]["Model"];
export type CatalogAnswer = paths["/api/v1/catalog"]["get"]["responses"]["200"]["content"]["application/json"];
export type ModelsAnswer = paths["/api/v1/models"]["get"]["responses"]["200"]["content"]["application/json"];
export type ModelWrite = paths["/api/v1/models"]["post"]["responses"]["201"]["content"]["application/json"];
export type ModelDeleted = paths["/api/v1/models/{name}"]["delete"]["responses"]["200"]["content"]["application/json"];
export type ModelCreate = components["schemas"]["ModelCreate"];

const runtimes: Record<string, string> = { llamacpp: "llama.cpp", vllm: "vLLM" };
const tasks: Record<string, string> = { chat: "Conversation", embed: "Vectorisation" };

export function runtimeText(runtime: string): string {
  return runtimes[runtime] ?? runtime;
}

export function taskText(task: string): string {
  return tasks[task] ?? task;
}

// takesGpu: only vLLM entries take a GPU fraction or a GPU count.
export function takesGpu(runtime: string): boolean {
  return runtime === "vllm";
}

export function gpuMemoryText(gib: number): string {
  return gib > 0 ? `${formatInteger(gib)} Gio` : "aucune (CPU)";
}

// modelPhaseText: a phase not set yet (the operator has not looked at the
// instance) is pending.
export function modelPhaseText(phase: string): string {
  return phaseLabel(phase === "" ? "Pending" : phase);
}

// isFinalPhase: Running and Failed do not change without a new event; the
// screen reads again what is in another phase.
export function isFinalPhase(phase: string): boolean {
  return phase === "Running" || phase === "Failed";
}

// replicasText: ready replicas over the minimum requested, and the maximum
// of the autoscaling when it is higher.
export function replicasText(r: Model["replicas"]): string {
  const base = `${formatInteger(r.ready)} / ${formatInteger(r.min)}`;
  return r.max > r.min ? `${base} (jusqu'à ${formatInteger(r.max)})` : base;
}

export function gpuText(gpu: Model["gpu"]): string {
  if (gpu.fraction !== "") {
    const n = Number(gpu.fraction);
    return `${Number.isNaN(n) ? gpu.fraction : formatDecimal(n)} GPU`;
  }
  return gpu.count > 0 ? `${formatInteger(gpu.count)} GPU` : "—";
}

// deletePath is the route that removes m: shared, or of its tenant.
export function deletePath(m: Model): string {
  const name = encodeURIComponent(m.name);
  return m.shared ? `/api/v1/models/${name}` : `/api/v1/tenants/${encodeURIComponent(m.tenant)}/models/${name}`;
}
