// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { cliHint, EquivalentCommand, shq } from "./EquivalentCommand";

describe("EquivalentCommand", () => {
  it("shows nothing without a command", () => {
    const { container } = render(<EquivalentCommand cli={undefined} />);
    expect(container.childNodes).toHaveLength(0);
    const empty = render(<EquivalentCommand cli="" />);
    expect(empty.container.childNodes).toHaveLength(0);
    expect(screen.queryByRole("region", { name: "Commande équivalente" })).toBeNull();
  });

  it("shows the command as text and copies it", async () => {
    const writeText = vi.fn(() => Promise.resolve());
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    const cli = "jazo tenant create 'a<script>' --yes";
    render(<EquivalentCommand cli={cli} />);
    const region = screen.getByRole("region", { name: "Commande équivalente" });
    expect(region.querySelector("code")?.textContent).toBe(cli);
    await userEvent.click(screen.getByRole("button", { name: "Copier" }));
    expect(writeText).toHaveBeenCalledWith(cli);
    expect(screen.getByRole("status").textContent).toBe("Commande copiée.");
  });

  it("makes the control characters of a hostile value visible and isolates its direction", () => {
    const cli = "jazo tenant create '\u202eexe.a\u0007b\u009b' --yes";
    render(<EquivalentCommand cli={cli} />);
    const code = screen.getByRole("region", { name: "Commande équivalente" }).querySelector("code");
    const bdi = code?.querySelector("bdi");
    expect(bdi).not.toBeNull();
    expect(bdi?.textContent).toBe("jazo tenant create '\u202eexe.a\ufffdb\ufffd' --yes");
    expect(code?.textContent).not.toMatch(/[\u0000-\u001f\u007f-\u009f]/);
  });
});

describe("cliHint", () => {
  it("quotes the tenant", () => {
    expect(cliHint("keys", { tenant: "equipe-a" })).toBe("jazo key list --tenant 'equipe-a'");
    expect(cliHint("keys", { tenant: "a'b" })).toBe(`jazo key list --tenant 'a'\\''b'`);
    expect(cliHint("tenants")).toBe("jazo tenant list");
    expect(shq("")).toBe("''");
  });
});
