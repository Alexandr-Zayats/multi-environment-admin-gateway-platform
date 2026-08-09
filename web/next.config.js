/** @type {import('next').NextConfig} */
const nextConfig = {
  reactStrictMode: true,
  async rewrites() {
    const gatewayURL = process.env.GATEWAY_INTERNAL_URL || 'http://gateway:8080';

    return [
      {
        source: '/api/:path*',
        destination: `${gatewayURL}/api/:path*`,
      },
      {
        source: '/metrics',
        destination: `${gatewayURL}/metrics`,
      },
    ];
  },
};

module.exports = nextConfig;
