// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { ApiError } from "@/api/errors";

import { Truncate } from "./Truncate";

// MAX_MESSAGE bounds what an error shows (a message of the API may be long).
const MAX_MESSAGE = 500;

// ErrorBanner shows an error of the API (its message, as text, cut and with
// control characters made visible) on the screen
// concerned; the other screens keep working.
export function ErrorBanner({ error, onRetry }: { error: ApiError | string; onRetry?: () => void }) {
  const message = typeof error === "string" ? error : error.message;
  return (
    <div role="alert" className="my-3 flex items-start justify-between gap-4 rounded border border-red-300 bg-red-50 p-3 text-sm text-red-900">
      <p className="break-words">
        <Truncate text={message} max={MAX_MESSAGE} />
      </p>
      {onRetry ? (
        <button type="button" onClick={onRetry} className="shrink-0 rounded border border-red-300 bg-white px-2 py-1 hover:bg-red-100">
          Réessayer
        </button>
      ) : null}
    </div>
  );
}
