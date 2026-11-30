// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { NextConfig } from "next";

// Static export embedded in jazo-api (ADR 0012, D33): no server rendering, no
// dynamic route, no image optimisation server, no source map shipped.
const nextConfig: NextConfig = {
  output: "export",
  trailingSlash: true,
  reactStrictMode: true,
  poweredByHeader: false,
  productionBrowserSourceMaps: false,
  images: { unoptimized: true },
};

export default nextConfig;
