// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { DataTable, type Column } from "./DataTable";

type Row = { name: string; display: string };
const columns: Column<Row>[] = [
  { key: "name", header: "Nom", cell: (r) => r.name },
  { key: "display", header: "Nom affiché", cell: (r) => r.display },
];

describe("DataTable", () => {
  it("renders hostile values as text, one row each", () => {
    const rows = [
      { name: "equipe-a", display: "<script>alert(1)</script>" },
      { name: "equipe-b", display: '<img src=x onerror="alert(1)">' },
    ];
    const { container } = render(<DataTable caption="Locataires" columns={columns} rows={rows} rowKey={(r) => r.name} />);
    const table = screen.getByRole("table", { name: "Locataires" });
    expect(within(table).getAllByRole("row")).toHaveLength(3);
    expect(within(table).getByRole("columnheader", { name: "Nom affiché" })).toBeTruthy();
    expect(within(table).getByText("<script>alert(1)</script>")).toBeTruthy();
    expect(within(table).getByText('<img src=x onerror="alert(1)">')).toBeTruthy();
    expect(container.querySelector("script, img")).toBeNull();
  });

  it("says when there is nothing", () => {
    render(<DataTable caption="Clés" columns={columns} rows={[]} rowKey={(r) => r.name} empty="Aucune clé." />);
    expect(screen.getByText("Aucune clé.")).toBeTruthy();
  });
});
