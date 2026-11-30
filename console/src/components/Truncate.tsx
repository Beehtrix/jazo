// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// A value of the API shown as text, cut after max characters (the value, up
// to 2 000 characters, in the title), control characters made visible, and
// isolated for bidirectional text (<bdi>): a U+202E inside the value does not
// reorder what follows it.

const REPLACEMENT = "�";

export function printable(text: string): string {
  let out = "";
  for (const ch of text) {
    const c = ch.codePointAt(0) ?? 0;
    out += c < 0x20 || (c >= 0x7f && c < 0xa0) ? REPLACEMENT : ch;
  }
  return out;
}

export function Truncate({ text, max }: { text: string; max: number }) {
  const clean = printable(text);
  const chars = Array.from(clean);
  if (chars.length <= max) {
    return <bdi>{clean}</bdi>;
  }
  return (
    <bdi title={chars.slice(0, 2000).join("")}>
      {chars.slice(0, max).join("")}
      <span aria-hidden="true">…</span>
    </bdi>
  );
}
