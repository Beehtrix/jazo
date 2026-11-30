// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// The return address of the issuer (redirect URI of the client jazo-console).
// The AuthProvider of the layout completes the sign-in here, then goes back
// to the screen the person was on; the Shell shows the progress or the error.
export default function Callback() {
  return null;
}
