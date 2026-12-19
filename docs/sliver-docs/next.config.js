/** @type {import('next').NextConfig} */
const nextConfig = {
  output: 'export',
  trailingSlash: true,
  reactStrictMode: true,
  images: {
    unoptimized: true,
  },
  experimental: {
    scrollRestoration: true,
    // Keep the runtime in external scripts. The static CSP blocks inline route bootstraps.
    turbopackSharedRuntime: false,
  },
};

module.exports = nextConfig;
