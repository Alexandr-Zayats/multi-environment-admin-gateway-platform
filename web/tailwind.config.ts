import type { Config } from 'tailwindcss';

const config: Config = {
  content: [
    './pages/**/*.{js,ts,jsx,tsx}',
    './app/**/*.{js,ts,jsx,tsx}',
    './components/**/*.{js,ts,jsx,tsx}',
    './lib/**/*.{js,ts,jsx,tsx}',
  ],
  theme: {
    extend: {
      colors: {
        surface: {
          DEFAULT: '#020617',
          base: '#020617',
          card: '#0f172a',
          raised: '#0f172a',
          hover: '#172033',
          border: '#1e293b',
          input: '#111827',
          panel: '#111827',
          muted: '#1e293b',
        },
        status: {
          ok: '#34d399',
          warning: '#facc15',
          error: '#f87171',
          neutral: '#64748b',
          'ok-dim': '#064e3b',
          'warning-dim': '#713f12',
          'error-dim': '#7f1d1d',
          'neutral-dim': '#0f172a',
        },
        brand: {
          DEFAULT: '#818cf8',
          hover: '#a5b4fc',
          muted: '#312e81',
          text: '#e0e7ff',
        },
        content: {
          primary: '#f8fafc',
          secondary: '#94a3b8',
          muted: '#64748b',
          inverse: '#020617',
        },
        border: {
          subtle: '#1e293b',
          strong: '#334155',
        },
        accent: {
          primary: '#818cf8',
          success: '#34d399',
          warning: '#facc15',
          danger: '#f87171',
        },
      },
      spacing: {
        sidebar: '17.5rem',
        'sidebar-collapsed': '3.5rem',
      },
      borderRadius: {
        card: '0.625rem',
        panel: '0.5rem',
      },
      boxShadow: {
        panel: '0 12px 40px rgba(0, 0, 0, 0.22)',
      },
      fontSize: {
        'display-sm': ['1.5rem', { lineHeight: '2rem', fontWeight: '600' }],
        'body-sm': ['0.875rem', { lineHeight: '1.35rem' }],
        caption: ['0.75rem', { lineHeight: '1rem' }],
      },
    },
  },
  plugins: [],
};

export default config;
