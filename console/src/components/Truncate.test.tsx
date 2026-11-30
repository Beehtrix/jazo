// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Truncate } from "./Truncate";

const hostile = "<script>alert(1)</script>";

describe("Truncate", () => {
  it("renders a hostile value as text", () => {
    const { container } = render(<Truncate text={hostile} max={100} />);
    expect(container.textContent).toBe(hostile);
    expect(container.querySelector("script")).toBeNull();
  });

  it("cuts after max characters and keeps the value in the title", () => {
    const long = "x".repeat(10_000);
    const { container } = render(<Truncate text={long} max={40} />);
    expect(container.textContent).toBe("x".repeat(40) + "…");
    expect(container.querySelector("[title]")?.getAttribute("title")).toHaveLength(2000);
  });

  it("makes control characters visible", () => {
    const { container } = render(<Truncate text={"a\u0000b\nc\u001bd"} max={100} />);
    expect(container.textContent).toBe("a�b�c�d");
  });

  it("does not cut a character in two", () => {
    const { container } = render(<Truncate text={"😀😀😀"} max={2} />);
    expect(container.textContent).toBe("😀😀…");
  });

  it("keeps whole characters in the title", () => {
    const text = "a".repeat(1999) + "😀".repeat(5);
    const { container } = render(<Truncate text={text} max={10} />);
    const title = container.querySelector("[title]")?.getAttribute("title") ?? "";
    expect(Array.from(title)).toHaveLength(2000);
    expect(title.endsWith("😀")).toBe(true);
  });

  it("isolates its text for bidirectional rendering: a U+202E inside does not reach what follows", () => {
    const { container } = render(
      <p>
        <Truncate text={"\u202egnp.exe"} max={100} />
        suite
      </p>,
    );
    const bdi = container.querySelector("bdi");
    expect(bdi?.textContent).toBe("\u202egnp.exe");
    expect(container.querySelector("p")?.lastChild?.textContent).toBe("suite");
    expect(bdi?.contains(container.querySelector("p")?.lastChild ?? null)).toBe(false);
  });

  it("isolates a cut text too, keeping its title", () => {
    const { container } = render(<Truncate text={"\u202e" + "x".repeat(50)} max={10} />);
    const bdi = container.querySelector("bdi");
    expect(bdi?.getAttribute("title")).toBe("\u202e" + "x".repeat(50));
    expect(bdi?.textContent).toBe("\u202e" + "x".repeat(9) + "…");
  });
});
