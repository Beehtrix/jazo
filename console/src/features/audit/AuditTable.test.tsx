// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { entry } from "@/test-utils/fakeApi";

import { AuditTable } from "./AuditTable";

describe("AuditTable", () => {
  it("says when the period holds no entry", () => {
    render(<AuditTable entries={[]} showEndUser={false} />);
    expect(screen.getByText("Aucune entrée sur la période.")).toBeTruthy();
    expect(screen.getByText("0 entrée, les plus récentes d'abord.")).toBeTruthy();
  });

  it("names the calls without a team, counts the entries, and makes control characters visible", () => {
    render(<AuditTable entries={[entry({ tenant: "_platform", key: "ligne\nretour\u001b[31m" }), entry({ id: "chatcmpl-2" })]} showEndUser={false} />);
    const rows = within(screen.getByRole("table", { name: "Journal d'audit" })).getAllByRole("row");
    expect(within(rows[1] as HTMLElement).getAllByRole("cell")[1]?.textContent).toBe("Appels sans équipe");
    expect(within(rows[1] as HTMLElement).getAllByRole("cell")[2]?.textContent).toBe("ligne�retour�[31m");
    expect(screen.getByText("2 entrées, les plus récentes d'abord.")).toBeTruthy();
  });

  it("never shows end_user without showEndUser, even when the API sends it", () => {
    render(<AuditTable entries={[entry({ end_user: "alice@equipe-a.example" })]} showEndUser={false} />);
    expect(screen.queryByText("alice@equipe-a.example")).toBeNull();
  });
});
