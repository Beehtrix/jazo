// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { describe, expect, it } from "vitest";

import { useReturnFocus } from "./useReturnFocus";

function Screen() {
  const { fallbackRef, remember, restore } = useReturnFocus<HTMLHeadingElement>();
  const [rows, setRows] = useState(["a", "b"]);
  return (
    <>
      <h1 ref={fallbackRef} tabIndex={-1}>
        Titre
      </h1>
      {rows.map((r) => (
        <button key={r} type="button" onClick={(e) => remember(e.currentTarget)}>
          {r}
        </button>
      ))}
      <button type="button" onClick={restore}>
        fermer
      </button>
      <button
        type="button"
        onClick={() => {
          setRows(["b"]);
          restore();
        }}
      >
        retirer a
      </button>
    </>
  );
}

describe("useReturnFocus", () => {
  it("gives the focus back to the opener, or to the fallback once the opener is gone", async () => {
    render(<Screen />);
    await userEvent.click(screen.getByRole("button", { name: "a" }));
    await userEvent.click(screen.getByRole("button", { name: "fermer" }));
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "a" }));
    await userEvent.click(screen.getByRole("button", { name: "retirer a" }));
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Titre" }));
  });
});
