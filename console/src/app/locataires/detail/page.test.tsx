// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import TenantDetailPage from "./page";

let query = "nom=equipe-a";
vi.mock("next/navigation", () => ({ useSearchParams: () => new URLSearchParams(query) }));
vi.mock("@/features/tenants/TenantDetail", () => ({ TenantDetail: ({ name }: { name: string | null }) => <p>locataire : {String(name)}</p> }));

describe("TenantDetailPage", () => {
  it("gives the tenant of the query string to the detail", () => {
    render(<TenantDetailPage />);
    expect(screen.getByText("locataire : equipe-a")).toBeTruthy();
  });

  it("gives null without nom", () => {
    query = "";
    render(<TenantDetailPage />);
    expect(screen.getByText("locataire : null")).toBeTruthy();
  });
});
