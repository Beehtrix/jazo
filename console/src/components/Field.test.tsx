// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { ErrorBanner } from "./ErrorBanner";
import { Field } from "./Field";
import { ApiError } from "@/api/errors";

describe("Field", () => {
  it("labels its control and ties the hint and the error to it", () => {
    render(
      <Field label="Nom du locataire" hint="Une étiquette DNS." error="Nom invalide.">
        {(p) => <input {...p} />}
      </Field>,
    );
    const input = screen.getByLabelText("Nom du locataire");
    expect(input.getAttribute("aria-invalid")).toBe("true");
    const described = (input.getAttribute("aria-describedby") ?? "").split(" ").map((id) => document.getElementById(id)?.textContent);
    expect(described).toEqual(["Une étiquette DNS.", "Nom invalide."]);
  });
});

describe("Field warning", () => {
  it("ties a warning to its control without marking it invalid", () => {
    render(
      <Field label="Modèles" hint="Un par ligne." warning="Aucune clé ne pourra être émise.">
        {(p) => <textarea {...p} />}
      </Field>,
    );
    const input = screen.getByLabelText("Modèles");
    expect(input.getAttribute("aria-invalid")).toBeNull();
    const described = (input.getAttribute("aria-describedby") ?? "").split(" ").map((id) => document.getElementById(id)?.textContent);
    expect(described).toEqual(["Un par ligne.", "Aucune clé ne pourra être émise."]);
  });
});

describe("ErrorBanner", () => {
  it("shows the message of the API as text", () => {
    render(<ErrorBanner error={new ApiError(503, "backend_unavailable", "<img src=x onerror=alert(1)> indisponible")} />);
    expect(screen.getByRole("alert").textContent).toBe("<img src=x onerror=alert(1)> indisponible");
    expect(document.querySelector("img")).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("cuts a long message and makes control characters visible", () => {
    const { unmount } = render(<ErrorBanner error={new ApiError(500, "internal", "x".repeat(10_000))} />);
    expect(screen.getByRole("alert").textContent).toBe("x".repeat(500) + "…");
    unmount();
    render(<ErrorBanner error={"a\u0000b\u001bc"} />);
    expect(screen.getByRole("alert").textContent).toBe("a\uFFFDb\uFFFDc");
  });
});
