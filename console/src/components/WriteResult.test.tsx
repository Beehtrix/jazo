// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { WriteResult } from "./WriteResult";

describe("WriteResult", () => {
  it("shows the message and the equivalent command", () => {
    render(<WriteResult message="Locataire « x » créé." cli="jazo tenant create 'x'" />);
    expect(screen.getByText("Locataire « x » créé.").getAttribute("role")).toBe("status");
    expect(screen.getByRole("region", { name: "Commande équivalente" }).textContent).toContain("jazo tenant create 'x'");
  });

  it("shows the note when the CLI has no equivalent", () => {
    render(<WriteResult message="Modifié." cli={undefined} noEquivalent="Pas de commande." />);
    expect(screen.queryByRole("region", { name: "Commande équivalente" })).toBeNull();
    expect(screen.getByText("Pas de commande.")).toBeTruthy();
  });
});
