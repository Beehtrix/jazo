// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Errors of jazo-api as the console shows them: the code and the message of
// the JSON error of the API (in French), or a code of the console when the
// answer is not one.
import type { components } from "./schema";

export type ErrorCode = components["schemas"]["Error"]["error"]["code"];

export const errorCodes = [
  "unauthenticated",
  "forbidden",
  "not_found",
  "invalid_request",
  "conflict",
  "backend_unavailable",
  "key_not_issued",
  "internal",
] as const satisfies readonly ErrorCode[];

// Every code of the contract is in errorCodes (compile-time check).
type Missing = Exclude<ErrorCode, (typeof errorCodes)[number]>;
const allCodesListed: Missing extends never ? true : never = true;
void allCodesListed;

export class ApiError extends Error {
  readonly status: number;
  readonly code: ErrorCode;

  constructor(status: number, code: ErrorCode, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

function isErrorCode(v: unknown): v is ErrorCode {
  return typeof v === "string" && (errorCodes as readonly string[]).includes(v);
}

export function unexpectedAnswer(status: number): ApiError {
  return new ApiError(status, "internal", `Réponse inattendue de l'API (${status}).`);
}

export function isJSON(res: Response): boolean {
  const type = (res.headers.get("Content-Type") ?? "").split(";")[0]?.trim().toLowerCase();
  return type === "application/json";
}

// errorFromResponse reads the JSON error of a non-2xx answer.
export async function errorFromResponse(res: Response): Promise<ApiError> {
  if (!isJSON(res)) {
    return unexpectedAnswer(res.status);
  }
  let body: unknown;
  try {
    body = await res.json();
  } catch {
    return unexpectedAnswer(res.status);
  }
  const err = (body as { error?: { code?: unknown; message?: unknown } } | null)?.error;
  if (!err || !isErrorCode(err.code) || typeof err.message !== "string") {
    return unexpectedAnswer(res.status);
  }
  return new ApiError(res.status, err.code, err.message);
}

// toApiError gives an ApiError for anything a call may throw.
export function toApiError(err: unknown): ApiError {
  if (err instanceof ApiError) {
    return err;
  }
  return new ApiError(0, "internal", "L'API est injoignable.");
}
