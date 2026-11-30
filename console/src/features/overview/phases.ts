// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// The phases of a model (ModelDeployment) in French; another phase is shown
// as the API gives it.
const labels: Record<string, string> = {
  Pending: "En attente",
  Downloading: "Téléchargement",
  Running: "En service",
  Failed: "En échec",
};

export function phaseLabel(phase: string): string {
  return labels[phase] ?? phase;
}
