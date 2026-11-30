// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import Home from "./page";

vi.mock("@/features/overview/Overview", () => ({ Overview: () => <h1>Vue d&apos;ensemble</h1> }));

describe("Home", () => {
  it("is the overview", () => {
    render(<Home />);
    expect(screen.getByRole("heading", { level: 1, name: "Vue d'ensemble" })).toBeTruthy();
  });
});
