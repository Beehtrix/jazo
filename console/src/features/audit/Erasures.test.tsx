// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { ApiError } from "@/api/errors";

import { Erasures, erasureStatusText } from "./Erasures";

describe("Erasures", () => {
  it("translates the statuses of Loki", () => {
    expect(["received", "processed", "40% Complete", "unknown", "autre"].map(erasureStatusText)).toEqual([
      "Reçue",
      "Traitée",
      "En cours (40 %)",
      "Inconnu",
      "autre",
    ]);
  });

  it("says when there is no request", () => {
    render(<Erasures erasures={[]} loading={false} onRetry={() => undefined} />);
    expect(within(screen.getByRole("table", { name: "Demandes d'effacement" })).getByText("Aucune demande d'effacement.")).toBeTruthy();
  });

  it("shows a banner with « Réessayer » when Loki is unreachable", () => {
    render(<Erasures error={new ApiError(503, "backend_unavailable", "Le journal d'audit est momentanément injoignable.")} loading={false} onRetry={() => undefined} />);
    const alert = screen.getByRole("alert");
    expect(alert.textContent).toContain("Le journal d'audit est momentanément injoignable.");
    expect(within(alert).getByRole("button", { name: "Réessayer" })).toBeTruthy();
    expect(screen.queryByRole("table")).toBeNull();
  });
});
