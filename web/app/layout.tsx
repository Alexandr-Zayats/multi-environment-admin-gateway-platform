import type { ReactNode } from 'react';
import '../styles.css';

export const metadata = {
  title: 'Environment Portal',
  description: 'Internal multi-environment administration gateway.',
};

export default function RootLayout({ children }: { children: ReactNode }) {
  return (
    <html lang="en">
      <body>{children}</body>
    </html>
  );
}
