// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { KeyValueOnce } from "./KeyValueOnce";

const CANARY = "sk-canary-7f3a9c1e5b2d4086";

describe("KeyValueOnce", () => {
  it("shows the value with its warning and copies it with the Clipboard API", async () => {
    const writeText = vi.fn(() => Promise.resolve());
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    render(<KeyValueOnce value={CANARY} />);
    expect(screen.getByText("Cette valeur ne sera plus affichée.", { exact: false })).toBeTruthy();
    const region = screen.getByRole("region", { name: "Valeur de la clé" });
    expect(region.querySelector("code")?.textContent).toBe(CANARY);
    await userEvent.click(screen.getByRole("button", { name: "Copier la valeur" }));
    expect(writeText).toHaveBeenCalledWith(CANARY);
    expect(screen.getByRole("status").textContent).toBe("Valeur copiée.");
  });

  it("says so when the copy fails, without repeating the value", async () => {
    const writeText = vi.fn(() => Promise.reject(new Error(`refused ${CANARY}`)));
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    render(<KeyValueOnce value={CANARY} />);
    await userEvent.click(screen.getByRole("button", { name: "Copier la valeur" }));
    expect(screen.getByRole("status").textContent).toBe("Copie impossible : sélectionnez la valeur et copiez-la.");
  });
});
